package pbac_test

import (
	"errors"
	"strings"
	"testing"

	"go.laravel.com/db"
	"go.laravel.com/schema"

	"github.com/kirchDev/laravel-go-pbac"
)

func TestSpatieReportsAllFlatGuardCollisions(t *testing.T) {
	t.Parallel()
	for _, commit := range []bool{false, true} {
		client := spatieApp(t, ignoringCase())
		ctx := client.Context()
		seedSpatie(t, ctx)
		check(t, db.Table("roles").Insert(ctx,
			db.Values{"id": 3, "name": "EDITOR", "guard_name": "api"},
			db.Values{"id": 4, "name": "integrator", "guard_name": "internal"},
		))
		_, err := pbac.MigrateFromSpatie(ctx, options(func(o *pbac.SpatieOptions) { o.Commit = commit }))
		var aborted *pbac.SpatieError
		if !errors.As(err, &aborted) {
			t.Fatalf("commit %t: expected a guard conflict, got %v", commit, err)
		}
		for _, want := range []string{"editor (guards: api, web)", "integrator (guards: api, internal)", "-guard", "-guard-prefix", "-merge-guards"} {
			if !strings.Contains(err.Error(), want) {
				t.Errorf("commit %t: conflict should include %q, got %v", commit, want, err)
			}
		}
		for _, table := range pbacTableNames {
			client.AssertDatabaseCount(table, 0)
		}
	}
}

func TestSpatieFlatGuardImportOptions(t *testing.T) {
	t.Parallel()
	for _, tc := range []struct {
		name      string
		flags     string
		webRole   string
		apiRole   string
		webAllows bool
	}{
		{name: "select one guard", flags: "--guard=api", apiRole: "editor"},
		{name: "prefix roles", flags: "--guard-prefix", apiRole: "api:editor", webRole: "web:editor", webAllows: true},
		{name: "merge explicitly", flags: "--merge-guards", apiRole: "editor", webRole: "editor", webAllows: true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			client := spatieApp(t, withConfig(func(cfg *pbac.Config) {
				cfg.Tables = pbacTables()
				cfg.SpatieMigrationCommand = true
			}))
			ctx := client.Context()
			seedSpatie(t, ctx)
			must(db.Table("roles").WhereEq("id", 2).Update(ctx, db.Values{"name": "editor"}))
			command := "pbac:migrate-from-spatie --commit " + tc.flags
			client.Command(command).AssertSuccessful()
			client.Command(command).AssertSuccessful()

			api, web := &User{ID: 11}, &User{ID: 10}
			if !must(pbac.HasRoleIn(ctx, pbac.Global(), api, pbac.Named(tc.apiRole))) {
				t.Fatalf("the API holder did not get %s", tc.apiRole)
			}
			if got := must(pbac.Roles(ctx, web)); tc.webAllows && (len(got) != 1 || got[0].Name != tc.webRole) || !tc.webAllows && len(got) != 0 {
				t.Fatalf("unexpected roles for the web holder: %v", got)
			}
			ability := "tokens.create"
			if tc.flags == "--guard-prefix" {
				ability = "api:" + ability
			}
			if !allows(t, ctx, api, ability) || allows(t, ctx, web, ability) != (tc.flags == "--merge-guards") {
				t.Fatal("the import applied grants to the wrong holders")
			}
		})
	}
}

func TestSpatieMergeGuardsKeepsTeamConflictChecks(t *testing.T) {
	t.Parallel()
	client := spatieApp(t)
	ctx := client.Context()
	seedSpatie(t, ctx)
	must(db.Table("roles").WhereEq("id", 2).Update(ctx, db.Values{"name": "editor"}))
	_, err := pbac.MigrateFromSpatie(ctx, options(func(o *pbac.SpatieOptions) {
		withTeams(o)
		o.MergeGuards = true
	}))
	if err == nil || !strings.Contains(err.Error(), "conflicting roles: editor") {
		t.Fatalf("expected team imports to reject global role collisions, got %v", err)
	}
	for _, table := range pbacTableNames {
		client.AssertDatabaseCount(table, 0)
	}
}

func TestSpatieRejectsNoncanonicalHolderKeys(t *testing.T) {
	t.Parallel()
	for _, source := range []string{"model_has_roles", "model_has_permissions"} {
		t.Run(source, func(t *testing.T) {
			t.Parallel()
			client := spatieApp(t)
			ctx := client.Context()
			check(t, schema.Alter(ctx, source, func(table *schema.Blueprint) { table.String("model_id").Change() }))
			seedSpatie(t, ctx)
			must(db.Table(source).WhereEq("model_type", "user").Update(ctx, db.Values{"model_id": "01"}))
			for _, commit := range []bool{false, true} {
				_, err := pbac.MigrateFromSpatie(ctx, options(func(o *pbac.SpatieOptions) {
					o.Commit = commit
					o.CollapseDirectPermissions = source == "model_has_permissions"
				}))
				var aborted *pbac.SpatieError
				if !errors.As(err, &aborted) || !strings.Contains(err.Error(), "holder key \"01\" in source table ["+source+"]") {
					t.Fatalf("expected exact holder key validation, got %v", err)
				}
				for _, table := range pbacTableNames {
					client.AssertDatabaseCount(table, 0)
				}
			}
		})
	}
}
