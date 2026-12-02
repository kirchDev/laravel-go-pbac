package pbac_test

import (
	"context"
	"errors"
	"slices"
	"testing"

	"go.laravel.com/db"
	"go.laravel.com/laraveltest"
	"go.laravel.com/schema"

	"github.com/kirchDev/laravel-go-pbac"
	"github.com/kirchDev/laravel-go-pbac/migrations"
)

var pbacTables = migrations.Tables{
	Roles:              "pbac_roles",
	Permissions:        "pbac_permissions",
	RoleHasPermissions: "pbac_role_has_permissions",
	ModelHasRoles:      "pbac_model_has_roles",
}

// spatieApp builds an application whose PBAC tables sit beside a
// spatie/laravel-permission installation.
func spatieApp(t *testing.T, organisations bool, with ...laraveltest.Option) *laraveltest.Client {
	t.Helper()
	with = append([]laraveltest.Option{withConfig(func(cfg *pbac.Config) {
		cfg.Tables = pbacTables
		cfg.OrganisationEnabled = organisations
	})}, with...)
	client := newApp(t, with...)
	ctx := client.Context()

	check(t, schema.Create(ctx, "permissions", func(table *schema.Blueprint) {
		table.ID()
		table.String("name")
		table.String("guard_name")
		table.Timestamps()
	}))
	check(t, schema.Create(ctx, "roles", func(table *schema.Blueprint) {
		table.ID()
		table.BigInteger("team_id").Nullable()
		table.String("name")
		table.String("guard_name")
		table.Timestamps()
	}))
	check(t, schema.Create(ctx, "role_has_permissions", func(table *schema.Blueprint) {
		table.BigInteger("permission_id")
		table.BigInteger("role_id")
	}))
	check(t, schema.Create(ctx, "model_has_roles", func(table *schema.Blueprint) {
		table.BigInteger("role_id")
		table.BigInteger("team_id").Nullable()
		table.String("model_type")
		table.BigInteger("model_id")
	}))
	check(t, schema.Create(ctx, "model_has_permissions", func(table *schema.Blueprint) {
		table.BigInteger("permission_id")
		table.BigInteger("team_id").Nullable()
		table.String("model_type")
		table.BigInteger("model_id")
	}))

	return client
}

const stamp = "2024-01-01 00:00:00"

// seedSpatie writes a small spatie installation: two permissions of the web
// guard and one of the api guard, a team-bound editor role and an api role,
// their grants, two assignments and a direct permission.
func seedSpatie(t *testing.T, ctx context.Context) {
	t.Helper()
	check(t, db.Table("permissions").Insert(ctx,
		db.Values{"id": 1, "name": "posts.update", "guard_name": "web", "created_at": stamp, "updated_at": stamp},
		db.Values{"id": 2, "name": "posts.delete", "guard_name": "web", "created_at": stamp, "updated_at": stamp},
		db.Values{"id": 3, "name": "tokens.create", "guard_name": "api", "created_at": stamp, "updated_at": stamp},
	))
	check(t, db.Table("roles").Insert(ctx,
		db.Values{"id": 1, "team_id": 7, "name": "editor", "guard_name": "web", "created_at": stamp, "updated_at": stamp},
		db.Values{"id": 2, "team_id": nil, "name": "integrator", "guard_name": "api", "created_at": stamp, "updated_at": stamp},
	))
	check(t, db.Table("role_has_permissions").Insert(ctx,
		db.Values{"permission_id": 1, "role_id": 1},
		db.Values{"permission_id": 2, "role_id": 1},
		db.Values{"permission_id": 3, "role_id": 2},
	))
	check(t, db.Table("model_has_roles").Insert(ctx,
		db.Values{"role_id": 1, "team_id": 7, "model_type": "user", "model_id": 10},
		db.Values{"role_id": 2, "team_id": nil, "model_type": "user", "model_id": 11},
	))
	check(t, db.Table("model_has_permissions").Insert(ctx,
		db.Values{"permission_id": 2, "team_id": nil, "model_type": "user", "model_id": 12},
	))
}

func options(change func(o *pbac.SpatieOptions)) pbac.SpatieOptions {
	o := pbac.DefaultSpatieOptions()
	if change != nil {
		change(&o)
	}

	return o
}

func TestADryRunCountsWithoutWriting(t *testing.T) {
	t.Parallel()
	client := spatieApp(t, false)
	ctx := client.Context()
	seedSpatie(t, ctx)

	result := must(pbac.MigrateFromSpatie(ctx, options(nil)))

	want := pbac.SpatieResult{Permissions: 3, Roles: 2, RolePermissions: 3, RoleAssignments: 2}
	if result != want {
		t.Fatalf("got %+v, want %+v", result, want)
	}
	for _, table := range []string{"pbac_permissions", "pbac_roles", "pbac_role_has_permissions", "pbac_model_has_roles"} {
		client.AssertDatabaseEmpty(table)
	}
}

func TestACommittedRunCopiesEverything(t *testing.T) {
	t.Parallel()
	client := spatieApp(t, false)
	ctx := client.Context()
	seedSpatie(t, ctx)

	result := must(pbac.MigrateFromSpatie(ctx, options(func(o *pbac.SpatieOptions) { o.Commit = true })))
	if !result.Committed {
		t.Fatal("the run was committed")
	}

	client.AssertDatabaseCount("pbac_permissions", 3).
		AssertDatabaseCount("pbac_roles", 2).
		AssertDatabaseCount("pbac_role_has_permissions", 3).
		AssertDatabaseCount("pbac_model_has_roles", 2).
		AssertDatabaseHas("pbac_permissions", db.Values{"name": "posts.update", "created_at": stamp})
	if !allows(t, ctx, &User{ID: 10}, "posts.delete") || !allows(t, ctx, &User{ID: 11}, "tokens.create") {
		t.Fatal("the copied grants authorize")
	}
	if allows(t, ctx, &User{ID: 11}, "posts.update") {
		t.Fatal("the integrator has no posts.update")
	}

	// A second run updates what the first copied instead of copying it twice.
	must(pbac.MigrateFromSpatie(ctx, options(func(o *pbac.SpatieOptions) { o.Commit = true })))
	client.AssertDatabaseCount("pbac_permissions", 3).
		AssertDatabaseCount("pbac_roles", 2).
		AssertDatabaseCount("pbac_role_has_permissions", 3).
		AssertDatabaseCount("pbac_model_has_roles", 2)
}

func TestAGuardFilterAndPrefixKeepGuardsApart(t *testing.T) {
	t.Parallel()
	client := spatieApp(t, false)
	ctx := client.Context()
	seedSpatie(t, ctx)

	result := must(pbac.MigrateFromSpatie(ctx, options(func(o *pbac.SpatieOptions) {
		o.Guard, o.GuardPrefix, o.Commit = "web", true, true
	})))

	if result.Permissions != 2 || result.Roles != 1 || result.RolePermissions != 2 || result.RoleAssignments != 1 {
		t.Fatalf("got %+v, want the web guard's rows only", result)
	}
	names := must(db.Table("pbac_permissions").OrderBy("name").Pluck[string](ctx, "name"))
	if !slices.Equal(names, []string{"web:posts.delete", "web:posts.update"}) {
		t.Fatalf("got %v", names)
	}
	if !allows(t, ctx, &User{ID: 10}, "web:posts.update") {
		t.Fatal("the prefixed grant authorizes")
	}
}

func TestTeamsBecomeOrganisations(t *testing.T) {
	t.Parallel()
	client := spatieApp(t, true)
	ctx := client.Context()
	seedSpatie(t, ctx)

	must(pbac.MigrateFromSpatie(ctx, options(func(o *pbac.SpatieOptions) { o.WithTeams, o.Commit = true, true })))

	client.AssertDatabaseHas("pbac_roles", db.Values{"name": "editor", "organisation_id": 7})
	user := &User{ID: 10}
	if !allows(t, pbac.WithOrganisation(ctx, 7), user, "posts.update") {
		t.Fatal("the editor role applies in team 7")
	}
	if allows(t, pbac.WithOrganisation(ctx, 8), user, "posts.update") {
		t.Fatal("the editor role doesn't apply in another organisation")
	}
	if !allows(t, ctx, &User{ID: 11}, "tokens.create") {
		t.Fatal("a role without a team stays global")
	}
}

func TestDirectPermissionsCollapseIntoARolePerModel(t *testing.T) {
	t.Parallel()
	client := spatieApp(t, false)
	ctx := client.Context()
	seedSpatie(t, ctx)

	result := must(pbac.MigrateFromSpatie(ctx, options(func(o *pbac.SpatieOptions) {
		o.CollapseDirectPermissions, o.Commit = true, true
	})))

	if result.DirectPermissions != 1 {
		t.Fatalf("got %+v", result)
	}
	client.AssertDatabaseHas("pbac_roles", db.Values{"name": "user:12"})
	if !allows(t, ctx, &User{ID: 12}, "posts.delete") {
		t.Fatal("the direct permission survives as a role")
	}

	for name, change := range map[string]func(o *pbac.SpatieOptions){
		"without a table name": func(o *pbac.SpatieOptions) { o.Source.ModelHasPermissions = "" },
		"with a missing table": func(o *pbac.SpatieOptions) { o.Source.ModelHasPermissions = "missing" },
	} {
		result := must(pbac.MigrateFromSpatie(ctx, options(func(o *pbac.SpatieOptions) {
			o.CollapseDirectPermissions = true
			change(o)
		})))
		if result.DirectPermissions != 0 {
			t.Errorf("%s: got %+v, want the step skipped", name, result)
		}
	}
}

func TestRowsWhoseSourceIsGoneAreSkipped(t *testing.T) {
	t.Parallel()
	client := spatieApp(t, false)
	ctx := client.Context()
	seedSpatie(t, ctx)
	check(t, db.Table("role_has_permissions").Insert(ctx,
		db.Values{"permission_id": 99, "role_id": 1},
		db.Values{"permission_id": 1, "role_id": 99},
	))
	check(t, db.Table("model_has_roles").Insert(ctx, db.Values{"role_id": 99, "model_type": "user", "model_id": 1}))
	check(t, db.Table("model_has_permissions").Insert(ctx, db.Values{"permission_id": 99, "model_type": "user", "model_id": 1}))

	result := must(pbac.MigrateFromSpatie(ctx, options(func(o *pbac.SpatieOptions) {
		o.CollapseDirectPermissions, o.Commit = true, true
	})))

	if result.RolePermissions != 3 || result.RoleAssignments != 2 || result.DirectPermissions != 1 {
		t.Fatalf("got %+v, want the dangling rows skipped", result)
	}
}

func TestTheRunRefusesToStartOnABadSetup(t *testing.T) {
	t.Parallel()
	overlapping := newApp(t).Context()
	_, err := pbac.MigrateFromSpatie(overlapping, options(nil))
	var spatie *pbac.SpatieError
	if !errors.As(err, &spatie) || spatie.Error() != "Source and target tables overlap on [roles]. Rename the PBAC tables in pbac.Config.Tables before running this command." {
		t.Fatalf("got %v", err)
	}

	ctx := spatieApp(t, false).Context()
	_, err = pbac.MigrateFromSpatie(ctx, options(func(o *pbac.SpatieOptions) { o.Source.Roles = "spatie_roles" }))
	if !errors.As(err, &spatie) || spatie.Error() != "Source table [spatie_roles] does not exist." {
		t.Fatalf("got %v", err)
	}
}

func TestAFailingRunLeavesNothingBehind(t *testing.T) {
	t.Parallel()
	client := spatieApp(t, false)
	ctx := client.Context()
	seedSpatie(t, ctx)
	// Teams can't be copied while organisations are disabled: the roles table
	// has no organisation column.
	_, err := pbac.MigrateFromSpatie(ctx, options(func(o *pbac.SpatieOptions) { o.WithTeams, o.Commit = true, true }))

	var spatie *pbac.SpatieError
	if !errors.As(err, &spatie) || spatie.Err == nil || spatie.StatusCode() != 500 {
		t.Fatalf("got %v, want an aborted run", err)
	}
	client.AssertDatabaseEmpty("pbac_permissions")
}

func TestTheCommandIsOptIn(t *testing.T) {
	t.Parallel()
	newApp(t).Command("pbac:migrate-from-spatie").AssertFailed()

	client := spatieApp(t, false, laraveltest.Env(map[string]string{"PBAC_ENABLE_SPATIE_MIGRATION_COMMAND": "true"}))
	ctx := client.Context()
	seedSpatie(t, ctx)

	client.Command("pbac:migrate-from-spatie").
		AssertSuccessful().
		AssertOutputContains("model_has_roles").
		AssertErrorOutputContains("Dry-run finished")
	client.AssertDatabaseEmpty("pbac_roles")

	client.Command("pbac:migrate-from-spatie --commit --guard=api").
		AssertSuccessful().
		AssertErrorOutputContains("Migration complete.")
	client.AssertDatabaseCount("pbac_roles", 1)

	client.Command("pbac:migrate-from-spatie --roles=missing").
		AssertFailed().
		AssertErrorOutputContains("Source table [missing] does not exist.")
}
