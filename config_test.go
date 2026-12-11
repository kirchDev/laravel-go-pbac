package pbac_test

import (
	"context"
	"errors"
	"log/slog"
	"strings"
	"testing"

	laravel "go.laravel.com"
	"go.laravel.com/config"
	"go.laravel.com/laraveltest"

	"github.com/kirchDev/laravel-go-pbac"
)

func TestConditionRegistrationRefusesAnEmptyNameOrNilCallback(t *testing.T) {
	allow := func(context.Context, any, pbac.Permission, []pbac.Target, any) (bool, error) {
		return true, nil
	}
	for _, conditions := range []map[string]pbac.Condition{{"": allow}, {"owner": nil}} {
		err := startWith(nil, func(cfg *pbac.Config) { cfg.Conditions = conditions })
		var configErr *pbac.ConfigError
		if !errors.As(err, &configErr) || configErr.Setting != "Conditions" {
			t.Fatalf("invalid condition registration returned %v", err)
		}
	}
}

func startWith(env map[string]string, change func(cfg *pbac.Config)) error {
	_, err := laravel.New(laravel.Options{
		Config:   laraveltest.Config(),
		Env:      config.NewEnv(env),
		Packages: []laravel.Package{pbac.New(change)},
	})

	return err
}

func TestUnusableSettingsStopTheApplication(t *testing.T) {
	t.Parallel()
	for name, tc := range map[string]struct {
		env    map[string]string
		change func(cfg *pbac.Config)
		want   string
	}{
		"an empty table name": {
			change: func(cfg *pbac.Config) { cfg.Tables.Roles = "" },
			want:   "pbac.Config.Tables.Roles is invalid",
		},
		"a column name with a quote": {
			change: func(cfg *pbac.Config) { cfg.Columns.ModelMorphKey = `model"id` },
			want:   "pbac.Config.Columns.ModelMorphKey is invalid",
		},
		"two tables with one name": {
			change: func(cfg *pbac.Config) { cfg.Tables.Permissions = "roles" },
			want:   "every table needs a name of its own",
		},
		"a lock table named like the policies": {
			change: func(cfg *pbac.Config) { cfg.Tables.AssignmentLocks = "policies" },
			want:   "every table needs a name of its own",
		},
		"an empty policy table name": {
			change: func(cfg *pbac.Config) { cfg.Tables.PolicyHasPermissions = "" },
			want:   "pbac.Config.Tables.PolicyHasPermissions is invalid",
		},
		"a former organisation column with a space": {
			change: func(cfg *pbac.Config) { cfg.Upgrade.OrganisationColumn = "tenant id" },
			want:   "pbac.Config.Upgrade.OrganisationColumn is invalid",
		},
		"an unknown key type": {
			change: func(cfg *pbac.Config) { cfg.Keys.ModelMorph = "snowflake" },
			want:   "pbac.Config.Keys.ModelMorph is invalid",
		},
		"an unknown log trigger in code": {
			change: func(cfg *pbac.Config) { cfg.LogOn = "sometimes" },
			want:   "pbac.Config.LogOn is invalid",
		},
		"no default morph": {
			change: func(cfg *pbac.Config) { cfg.DefaultMorph = "" },
			want:   "pbac.Config.DefaultMorph is invalid",
		},
		"an unknown log trigger in the environment": {
			env:  map[string]string{"PBAC_TRACE_LOG_ON": "sometimes"},
			want: "PBAC_TRACE_LOG_ON",
		},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			change := tc.change
			if change == nil {
				change = func(*pbac.Config) {}
			}
			err := startWith(tc.env, change)
			if err == nil || !strings.Contains(err.Error(), tc.want) {
				t.Fatalf("got %v, want an error containing %q", err, tc.want)
			}
		})
	}
}

func TestTheEnvironmentSetsTheSwitches(t *testing.T) {
	t.Parallel()
	var got pbac.Config
	err := startWith(map[string]string{
		"PBAC_MANAGE_EXISTING_PERMISSIONS_ONLY": "false",
		"PBAC_FALLBACK_TO_POLICIES":             "false",
		"PBAC_TRACE_REDACT":                     "false",
		"PBAC_TRACE_LOG":                        "true",
		"PBAC_TRACE_LOG_ON":                     "all",
		"PBAC_TRACE_LOG_LEVEL":                  "debug",
		"PBAC_DEFAULT_MORPH":                    "member",
		"PBAC_ENABLE_SPATIE_MIGRATION_COMMAND":  "true",
	}, func(cfg *pbac.Config) { got = *cfg })
	if err != nil {
		t.Fatal(err)
	}

	if got.ManageExistingPermissionsOnly || got.FallbackToPolicies ||
		got.RedactTraces == nil || *got.RedactTraces || !got.LogDecisions || got.LogOn != pbac.LogAll ||
		got.LogLevel != slog.LevelDebug || got.DefaultMorph != "member" || !got.SpatieMigrationCommand {
		t.Fatalf("got %+v", got)
	}
}

func TestTheDefaults(t *testing.T) {
	t.Parallel()
	var got pbac.Config
	if err := startWith(nil, func(cfg *pbac.Config) { got = *cfg }); err != nil {
		t.Fatal(err)
	}

	if !got.ManageExistingPermissionsOnly || !got.FallbackToPolicies ||
		got.RedactTraces != nil || got.LogDecisions || got.LogOn != pbac.LogDenials || got.LogLevel != slog.LevelInfo ||
		got.DefaultMorph != "user" || got.SpatieMigrationCommand {
		t.Fatalf("got %+v", got)
	}
	if got.Tables.Roles != "roles" || got.Columns.RolePivotKey != "role_id" || got.Keys.Primary != pbac.KeyID {
		t.Fatalf("got the schema %+v", got.Schema)
	}
	if got.Tables.Policies != "policies" || got.Tables.PolicyHasPermissions != "policy_has_permissions" ||
		got.Tables.AssignmentLocks != "pbac_assignment_locks" {
		t.Fatalf("got the tables %+v", got.Tables)
	}
	if got.Upgrade.OrganisationColumn != "organisation_id" || got.Upgrade.OrganisationMorphType != "" {
		t.Fatalf("got the upgrade settings %+v", got.Upgrade)
	}
}

func TestTheServiceKeepsItsSettings(t *testing.T) {
	t.Parallel()
	ctx := newApp(t, withConfig(func(cfg *pbac.Config) { cfg.DefaultMorph = "account" })).Context()

	if pbac.From(ctx).Config().DefaultMorph != "account" || pbac.From(ctx).Schema().Tables.Roles != "roles" {
		t.Fatal("From returns the installed package with its settings")
	}
}
