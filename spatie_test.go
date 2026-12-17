package pbac_test

import (
	"context"
	"errors"
	"slices"
	"strings"
	"testing"

	laravel "go.laravel.com"
	"go.laravel.com/db"
	"go.laravel.com/laraveltest"
	"go.laravel.com/schema"

	"github.com/kirchDev/laravel-go-pbac"
	"github.com/kirchDev/laravel-go-pbac/migrations"
)

// pbacTables gives the tables spatie also has names of their own.
func pbacTables() migrations.Tables {
	tables := migrations.DefaultSchema().Tables
	tables.Roles, tables.Permissions = "pbac_roles", "pbac_permissions"
	tables.RoleHasPermissions, tables.ModelHasRoles = "pbac_role_has_permissions", "pbac_model_has_roles"

	return tables
}

// spatieApp builds an application whose PBAC tables sit beside a
// spatie/laravel-permission installation.
func spatieApp(t *testing.T, with ...laraveltest.Option) *laraveltest.Client {
	t.Helper()
	with = append([]laraveltest.Option{withConfig(func(cfg *pbac.Config) { cfg.Tables = pbacTables() })}, with...)
	client := newApp(t, with...)
	spatieTables(t, client.Context(), func(table *schema.Blueprint, name string) { table.BigInteger(name) })

	return client
}

// spatieTables creates spatie's tables, whose roles and permissions have a
// key of the type key adds.
func spatieTables(t *testing.T, ctx context.Context, key func(table *schema.Blueprint, name string)) {
	t.Helper()
	check(t, schema.Create(ctx, "permissions", func(table *schema.Blueprint) {
		key(table, "id")
		table.String("name")
		table.String("guard_name")
		table.Timestamps()
		table.Primary("id")
	}))
	check(t, schema.Create(ctx, "roles", func(table *schema.Blueprint) {
		key(table, "id")
		table.BigInteger("team_id").Nullable()
		table.String("name")
		table.String("guard_name")
		table.Timestamps()
		table.Primary("id")
	}))
	check(t, schema.Create(ctx, "role_has_permissions", func(table *schema.Blueprint) {
		key(table, "permission_id")
		key(table, "role_id")
	}))
	check(t, schema.Create(ctx, "model_has_roles", func(table *schema.Blueprint) {
		key(table, "role_id")
		table.BigInteger("team_id").Nullable()
		table.String("model_type")
		table.BigInteger("model_id")
	}))
	check(t, schema.Create(ctx, "model_has_permissions", func(table *schema.Blueprint) {
		key(table, "permission_id")
		table.BigInteger("team_id").Nullable()
		table.String("model_type")
		table.BigInteger("model_id")
	}))
}

const stamp = "2024-01-01 00:00:00"

func seedPermissions(t *testing.T, ctx context.Context) {
	t.Helper()
	check(t, db.Table("permissions").Insert(ctx,
		db.Values{"id": 1, "name": "posts.update", "guard_name": "web", "created_at": stamp, "updated_at": stamp},
		db.Values{"id": 2, "name": "posts.delete", "guard_name": "web", "created_at": stamp, "updated_at": stamp},
		db.Values{"id": 3, "name": "tokens.create", "guard_name": "api", "created_at": stamp, "updated_at": stamp},
	))
}

// seedSpatie writes a small spatie installation without teams: two
// permissions of the web guard and one of the api guard, an editor role and
// an api role, their grants, two assignments and a direct permission.
func seedSpatie(t *testing.T, ctx context.Context) {
	t.Helper()
	seedPermissions(t, ctx)
	check(t, db.Table("roles").Insert(ctx,
		db.Values{"id": 1, "name": "editor", "guard_name": "web", "created_at": stamp, "updated_at": stamp},
		db.Values{"id": 2, "name": "integrator", "guard_name": "api", "created_at": stamp, "updated_at": stamp},
	))
	check(t, db.Table("role_has_permissions").Insert(ctx,
		db.Values{"permission_id": 1, "role_id": 1},
		db.Values{"permission_id": 2, "role_id": 1},
		db.Values{"permission_id": 3, "role_id": 2},
	))
	check(t, db.Table("model_has_roles").Insert(ctx,
		db.Values{"role_id": 1, "model_type": "user", "model_id": 10},
		db.Values{"role_id": 2, "model_type": "user", "model_id": 11},
	))
	check(t, db.Table("model_has_permissions").Insert(ctx,
		db.Values{"permission_id": 2, "model_type": "user", "model_id": 12},
	))
}

// seedTeams writes a spatie installation with teams: an editor role in team
// 7 and another in team 8 with fewer permissions, and a global support role
// that user 11 holds globally and user 12 holds in team 7.
func seedTeams(t *testing.T, ctx context.Context) {
	t.Helper()
	seedPermissions(t, ctx)
	check(t, db.Table("roles").Insert(ctx,
		db.Values{"id": 3, "team_id": 7, "name": "editor", "guard_name": "web", "created_at": stamp, "updated_at": stamp},
		db.Values{"id": 5, "team_id": 8, "name": "editor", "guard_name": "web", "created_at": stamp, "updated_at": stamp},
		db.Values{"id": 6, "team_id": nil, "name": "support", "guard_name": "web", "created_at": stamp, "updated_at": stamp},
	))
	check(t, db.Table("role_has_permissions").Insert(ctx,
		db.Values{"permission_id": 1, "role_id": 3},
		db.Values{"permission_id": 2, "role_id": 3},
		db.Values{"permission_id": 1, "role_id": 5},
		db.Values{"permission_id": 2, "role_id": 6},
	))
	check(t, db.Table("model_has_roles").Insert(ctx,
		db.Values{"role_id": 3, "team_id": 7, "model_type": "user", "model_id": 10},
		db.Values{"role_id": 5, "team_id": 8, "model_type": "user", "model_id": 10},
		db.Values{"role_id": 6, "team_id": nil, "model_type": "user", "model_id": 11},
		db.Values{"role_id": 6, "team_id": 7, "model_type": "user", "model_id": 12},
	))
}

func options(change func(o *pbac.SpatieOptions)) pbac.SpatieOptions {
	o := pbac.DefaultSpatieOptions()
	if change != nil {
		change(&o)
	}

	return o
}

func withTeams(o *pbac.SpatieOptions) { o.WithTeams, o.TeamType, o.Commit = true, "team", true }

var pbacTableNames = []string{"pbac_permissions", "pbac_roles", "pbac_role_has_permissions", "pbac_model_has_roles"}

func TestADryRunCountsWithoutWriting(t *testing.T) {
	t.Parallel()
	client := spatieApp(t)
	ctx := client.Context()
	seedSpatie(t, ctx)

	result := must(pbac.MigrateFromSpatie(ctx, options(nil)))

	want := pbac.SpatieResult{Permissions: 3, Roles: 2, RolePermissions: 3, RoleAssignments: 2}
	if result != want {
		t.Fatalf("got %+v, want %+v", result, want)
	}
	for _, table := range pbacTableNames {
		client.AssertDatabaseEmpty(table)
	}
}

func TestACommittedRunCopiesEverything(t *testing.T) {
	t.Parallel()
	client := spatieApp(t)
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
		AssertDatabaseHas("pbac_permissions", db.Values{"name": "posts.update", "created_at": stamp}).
		AssertDatabaseHas("pbac_roles", db.Values{"name": "editor", "context_type": nil, "context_id": nil})
	if !allows(t, ctx, &User{ID: 10}, "posts.delete") || !allows(t, ctx, &User{ID: 11}, "tokens.create") {
		t.Fatal("the copied grants authorize")
	}
	if allows(t, ctx, &User{ID: 11}, "posts.update") {
		t.Fatal("the integrator has no posts.update")
	}

	// A second run finds what the first copied instead of copying it twice.
	must(pbac.MigrateFromSpatie(ctx, options(func(o *pbac.SpatieOptions) { o.Commit = true })))
	client.AssertDatabaseCount("pbac_permissions", 3).
		AssertDatabaseCount("pbac_roles", 2).
		AssertDatabaseCount("pbac_role_has_permissions", 3).
		AssertDatabaseCount("pbac_model_has_roles", 2)
}

func TestAGuardFilterAndPrefixKeepGuardsApart(t *testing.T) {
	t.Parallel()
	client := spatieApp(t)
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

func TestTeamsStaySeparate(t *testing.T) {
	t.Parallel()
	client := spatieApp(t)
	ctx := client.Context()
	seedTeams(t, ctx)

	result := must(pbac.MigrateFromSpatie(ctx, options(withTeams)))
	if want := (pbac.SpatieResult{Permissions: 3, Roles: 3, RolePermissions: 4, RoleAssignments: 4, Committed: true}); result != want {
		t.Fatalf("got %+v, want %+v", result, want)
	}

	// A team's role and a global role keep the key they had.
	client.AssertDatabaseHas("pbac_roles", db.Values{"id": 3, "name": "editor", "context_type": "team", "context_id": "7"}).
		AssertDatabaseHas("pbac_roles", db.Values{"id": 5, "name": "editor", "context_type": "team", "context_id": "8"}).
		AssertDatabaseHas("pbac_roles", db.Values{"id": 6, "name": "support", "context_type": nil, "context_id": nil}).
		AssertDatabaseHas("pbac_roles", db.Values{"id": 7, "name": "support", "context_type": "team", "context_id": "7"}).
		AssertDatabaseCount("pbac_roles", 4)

	seven, eight := within(t, ctx, &Team{ID: 7}), within(t, ctx, &Team{ID: 8})
	editor := &User{ID: 10}
	if !allows(t, seven, editor, "posts.delete") || !allows(t, eight, editor, "posts.update") {
		t.Fatal("each team's editor grants what it granted in spatie")
	}
	if allows(t, eight, editor, "posts.delete") || allows(t, ctx, editor, "posts.update") {
		t.Fatal("team 7's grants don't reach team 8, and no team's role counts without its team")
	}

	if !allows(t, ctx, &User{ID: 11}, "posts.delete") || !allows(t, eight, &User{ID: 11}, "posts.delete") {
		t.Fatal("a global role held globally counts everywhere")
	}
	inTeam := &User{ID: 12}
	if !allows(t, seven, inTeam, "posts.delete") {
		t.Fatal("a global role held in team 7 counts in team 7")
	}
	if allows(t, eight, inTeam, "posts.delete") || allows(t, ctx, inTeam, "posts.delete") {
		t.Fatal("a global role held in team 7 counts nowhere else")
	}
	if !must(pbac.HasRoleIn(ctx, pbac.In(&Team{ID: 7}), inTeam, pbac.Named("support"))) ||
		must(pbac.HasRoleIn(ctx, pbac.Global(), inTeam, pbac.Named("support"))) {
		t.Fatal("the membership is assigned to team 7's role of the same name, not to the global one")
	}

	// A second run finds every role again, team 7's support included.
	must(pbac.MigrateFromSpatie(ctx, options(withTeams)))
	client.AssertDatabaseCount("pbac_roles", 4).
		AssertDatabaseCount("pbac_role_has_permissions", 5).
		AssertDatabaseCount("pbac_model_has_roles", 4)

	// A role created afterwards doesn't take a key a later run would want.
	later := must(pbac.FindOrCreateRole(ctx, "later"))
	if id, _ := later.ID.Int(); id <= 7 {
		t.Fatalf("got the key %d, want one above the copied keys", id)
	}
}

func TestRowsOfATeamStopARunWithoutTeams(t *testing.T) {
	t.Parallel()
	for name, tc := range map[string]struct {
		seed   func(ctx context.Context) error
		change func(o *pbac.SpatieOptions)
		want   string
	}{
		"a role of a team": {
			seed: func(ctx context.Context) error {
				_, err := db.Table("roles").WhereEq("id", 1).Update(ctx, db.Values{"team_id": 7})

				return err
			},
			want: "team-scoped rows in [roles] require -with-teams and -team-type",
		},
		"a global role held in a team": {
			seed: func(ctx context.Context) error {
				_, err := db.Table("model_has_roles").WhereEq("model_id", 10).Update(ctx, db.Values{"team_id": 7})

				return err
			},
			want: "team-scoped rows in [model_has_roles] require",
		},
		"a direct permission in a team": {
			seed: func(ctx context.Context) error {
				_, err := db.Table("model_has_permissions").Update(ctx, db.Values{"team_id": 7})

				return err
			},
			change: func(o *pbac.SpatieOptions) { o.CollapseDirectPermissions = true },
			want:   "team-scoped rows in [model_has_permissions] require",
		},
		"teams without the team's morph type": {
			seed:   func(context.Context) error { return nil },
			change: func(o *pbac.SpatieOptions) { o.WithTeams = true },
			want:   "-team-type",
		},
		"a team column the source doesn't have": {
			seed:   func(context.Context) error { return nil },
			change: func(o *pbac.SpatieOptions) { o.WithTeams, o.TeamType, o.TeamColumn = true, "team", "squad_id" },
			want:   "team column [squad_id] does not exist on source table [roles]",
		},
		"a unique key over a column the run doesn't know": {
			seed: func(ctx context.Context) error {
				_, err := db.Exec(ctx, "CREATE UNIQUE INDEX roles_tenant_unique ON roles (team_id, name, guard_name)")

				return err
			},
			change: func(o *pbac.SpatieOptions) { o.TeamColumn = "squad_id" },
			want:   "unresolved team column on source table [roles]: its key [roles_tenant_unique] includes [team_id]",
		},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			client := spatieApp(t)
			ctx := client.Context()
			seedSpatie(t, ctx)
			check(t, tc.seed(ctx))

			_, err := pbac.MigrateFromSpatie(ctx, options(func(o *pbac.SpatieOptions) {
				o.Commit = true
				if tc.change != nil {
					tc.change(o)
				}
			}))

			var spatie *pbac.SpatieError
			if !errors.As(err, &spatie) || !strings.Contains(err.Error(), tc.want) || spatie.StatusCode() != 500 {
				t.Fatalf("got %v, want an aborted run containing %q", err, tc.want)
			}
			for _, table := range pbacTableNames {
				client.AssertDatabaseEmpty(table)
			}
		})
	}

	// A direct permission in a team doesn't stop a run that leaves direct
	// permissions out.
	ctx := spatieApp(t).Context()
	seedSpatie(t, ctx)
	must(db.Table("model_has_permissions").Update(ctx, db.Values{"team_id": 7}))
	must(pbac.MigrateFromSpatie(ctx, options(func(o *pbac.SpatieOptions) { o.Commit = true })))
}

func TestEveryConflictStopsTheRunBeforeItWrites(t *testing.T) {
	t.Parallel()
	for name, tc := range map[string]struct {
		teams  bool
		before func(t *testing.T, ctx context.Context)
		change func(o *pbac.SpatieOptions)
		want   string
	}{
		"a role that already exists with other grants": {
			before: func(t *testing.T, ctx context.Context) { role(t, ctx, "editor", "posts.update") },
			want:   "conflicting roles: editor",
		},
		"a key that another role already has": {
			teams: true,
			before: func(t *testing.T, ctx context.Context) {
				check(t, db.Table("pbac_roles").Insert(ctx, db.Values{"id": 3, "name": "taken"}))
			},
			want: "conflicting roles: editor",
		},
		"a team's role that already exists with other grants": {
			teams:  true,
			before: func(t *testing.T, ctx context.Context) { teamRole(t, ctx, 7, "support", "posts.update") },
			want:   "conflicting roles: support (team 7)",
		},
		"a team's own role that grants something else than the global role held in the team": {
			teams: true,
			before: func(t *testing.T, ctx context.Context) {
				check(t, db.Table("roles").Insert(ctx, db.Values{"id": 9, "team_id": 7, "name": "support", "guard_name": "web"}))
			},
			want: "conflicting roles: support (team 7)",
		},
		"two global roles of one name": {
			teams: true,
			before: func(t *testing.T, ctx context.Context) {
				check(t, db.Table("roles").Insert(ctx, db.Values{"id": 9, "name": "support", "guard_name": "api"}))
			},
			want: "conflicting roles: support",
		},
		"a role assigned in another team than its own": {
			teams: true,
			before: func(t *testing.T, ctx context.Context) {
				check(t, db.Table("model_has_roles").Insert(ctx, db.Values{"role_id": 3, "team_id": 8, "model_type": "user", "model_id": 1}))
			},
			want: "role [3] of team 7 is assigned in team 8",
		},
		"two models whose direct permissions would share a role": {
			before: func(t *testing.T, ctx context.Context) {
				check(t, db.Table("model_has_permissions").Insert(ctx, db.Values{"permission_id": 1, "model_type": "admin", "model_id": 12}))
			},
			change: func(o *pbac.SpatieOptions) { o.CollapseDirectPermissions = true },
			want:   "conflicting roles: user:12",
		},
		"a source role named like a role for direct permissions": {
			before: func(t *testing.T, ctx context.Context) {
				check(t, db.Table("roles").Insert(ctx, db.Values{"id": 9, "name": "user:12", "guard_name": "web"}))
			},
			change: func(o *pbac.SpatieOptions) { o.CollapseDirectPermissions = true },
			want:   "conflicting roles: user:12",
		},
		"an existing role named like a role for direct permissions that others hold": {
			before: func(t *testing.T, ctx context.Context) {
				hold(t, ctx, &User{ID: 1}, role(t, ctx, "user:12"))
			},
			change: func(o *pbac.SpatieOptions) { o.CollapseDirectPermissions = true },
			want:   "conflicting roles: user:12",
		},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			client := spatieApp(t)
			ctx := client.Context()
			if tc.teams {
				seedTeams(t, ctx)
			} else {
				seedSpatie(t, ctx)
			}
			tc.before(t, ctx)
			counts := map[string]int{}
			for _, table := range pbacTableNames {
				counts[table] = must(db.Table(table).Count(ctx))
			}

			_, err := pbac.MigrateFromSpatie(ctx, options(func(o *pbac.SpatieOptions) {
				o.Commit = true
				if tc.teams {
					withTeams(o)
				}
				if tc.change != nil {
					tc.change(o)
				}
			}))

			var spatie *pbac.SpatieError
			if !errors.As(err, &spatie) || !strings.Contains(err.Error(), tc.want) {
				t.Fatalf("got %v, want an aborted run containing %q", err, tc.want)
			}
			for _, table := range pbacTableNames {
				client.AssertDatabaseCount(table, counts[table])
			}
		})
	}
}

// ignoringCase makes the PBAC roles compare their names without case, as the
// default collations of MySQL and MariaDB do.
func ignoringCase() laraveltest.Option {
	return laraveltest.OptionFunc(func(_ testing.TB, options *laravel.Options) {
		options.Migrations = append(options.Migrations, db.Migration{
			Name: "9999_01_01_000000_compare_role_names_without_case",
			Run: func(ctx context.Context) error {
				return schema.Alter(ctx, "pbac_roles", func(table *schema.Blueprint) {
					table.String("name").Collation("nocase").Change()
				})
			},
		})
	})
}

type spellingFixture struct {
	teams       bool
	uuidHolders bool
	seed        func(t *testing.T, ctx context.Context)
	// want is the conflict where the PBAC roles ignore case, in lower case.
	want string
}

func (fixture spellingFixture) app(t *testing.T, with ...laraveltest.Option) *laraveltest.Client {
	t.Helper()
	if fixture.uuidHolders {
		with = append(with, withConfig(func(cfg *pbac.Config) {
			cfg.Tables = pbacTables()
			cfg.Keys.ModelMorph = pbac.KeyUUID
		}))
	}
	client := spatieApp(t, with...)
	ctx := client.Context()
	switch {
	case fixture.uuidHolders:
		seedPermissions(t, ctx)
	case fixture.teams:
		seedTeams(t, ctx)
	default:
		seedSpatie(t, ctx)
	}
	fixture.seed(t, ctx)

	return client
}

// spellings seeds roles and direct permissions whose names differ in case
// only, each with grants of its own.
var spellings = map[string]spellingFixture{
	"a team's own role and the global role held in the team": {
		teams: true,
		seed: func(t *testing.T, ctx context.Context) {
			check(t, db.Table("roles").Insert(ctx, db.Values{"id": 9, "team_id": 7, "name": "Support", "guard_name": "web"}))
			check(t, db.Table("role_has_permissions").Insert(ctx, db.Values{"permission_id": 1, "role_id": 9}))
		},
		want: "conflicting roles: support (team 7)",
	},
	"two roles of one team": {
		teams: true,
		seed: func(t *testing.T, ctx context.Context) {
			check(t, db.Table("roles").Insert(ctx, db.Values{"id": 9, "team_id": 7, "name": "Editor", "guard_name": "web"}))
			check(t, db.Table("role_has_permissions").Insert(ctx, db.Values{"permission_id": 3, "role_id": 9}))
		},
		want: "conflicting roles: editor",
	},
	"the roles for the direct permissions of two models": {
		uuidHolders: true,
		seed: func(t *testing.T, ctx context.Context) {
			const key = "0190c3e2-7b3a-7cc0-8f00-0000000000ab"
			check(t, db.Table("model_has_permissions").Insert(ctx,
				db.Values{"permission_id": 1, "model_type": "user", "model_id": key},
				db.Values{"permission_id": 3, "model_type": "user", "model_id": strings.ToUpper(key)},
			))
		},
		want: "conflicting roles: user:0190c3e2-7b3a-7cc0-8f00-0000000000ab",
	},
	"a source role and the role for a model's direct permissions": {
		seed: func(t *testing.T, ctx context.Context) {
			check(t, db.Table("roles").Insert(ctx, db.Values{"id": 9, "name": "USER:12", "guard_name": "web"}))
			check(t, db.Table("role_has_permissions").Insert(ctx, db.Values{"permission_id": 1, "role_id": 9}))
		},
		want: "conflicting roles: user:12",
	},
}

func spellingOptions(teams bool) pbac.SpatieOptions {
	return options(func(o *pbac.SpatieOptions) {
		o.Commit, o.CollapseDirectPermissions = true, true
		if teams {
			withTeams(o)
		}
	})
}

func TestNamesTheDestinationHoldsEqualAreOneRole(t *testing.T) {
	t.Parallel()
	for name, tc := range spellings {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			client := tc.app(t, ignoringCase())
			ctx := client.Context()

			_, err := pbac.MigrateFromSpatie(ctx, spellingOptions(tc.teams))

			var spatie *pbac.SpatieError
			if !errors.As(err, &spatie) || !strings.Contains(strings.ToLower(err.Error()), tc.want) {
				t.Fatalf("got %v, want an aborted run containing %q: one role would get the grants of both", err, tc.want)
			}
			for _, table := range pbacTableNames {
				client.AssertDatabaseEmpty(table)
			}
		})
	}
}

func TestNamesTheDestinationTellsApartStayApart(t *testing.T) {
	t.Parallel()
	for name, tc := range spellings {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			ctx := tc.app(t).Context()
			before := must(db.Table("pbac_roles").Count(ctx))

			if _, err := pbac.MigrateFromSpatie(ctx, spellingOptions(tc.teams)); err != nil {
				t.Fatalf("got %v, want both spellings imported: these PBAC roles compare names byte for byte", err)
			}
			names := must(db.Table("pbac_roles").Pluck[string](ctx, "name"))
			lower := map[string]int{}
			for _, name := range names {
				lower[strings.ToLower(name)]++
			}
			if len(names) == before || !slices.ContainsFunc(names, func(name string) bool { return lower[strings.ToLower(name)] > 1 && name != strings.ToLower(name) }) {
				t.Fatalf("got the roles %v, want both spellings", names)
			}
		})
	}
}

// textKeys are the keys of a spatie installation whose roles and permissions
// have UUIDs.
var textKeys = map[string]string{
	"posts.update": "0190c3e2-7b3a-7cc0-8f00-0000000000a1",
	"posts.delete": "0190c3e2-7b3a-7cc0-8f00-0000000000a2",
	"editor":       "0190c3e2-7b3a-7cc0-8f00-0000000000b1",
	"support":      "0190c3e2-7b3a-7cc0-8f00-0000000000b2",
}

// seedTextKeys writes an editor role of team 7 and a global support role
// that user 12 holds in team 7, all under UUIDs.
func seedTextKeys(t *testing.T, ctx context.Context) {
	t.Helper()
	check(t, db.Table("permissions").Insert(ctx,
		db.Values{"id": textKeys["posts.update"], "name": "posts.update", "guard_name": "web"},
		db.Values{"id": textKeys["posts.delete"], "name": "posts.delete", "guard_name": "web"},
	))
	check(t, db.Table("roles").Insert(ctx,
		db.Values{"id": textKeys["editor"], "team_id": 7, "name": "editor", "guard_name": "web"},
		db.Values{"id": textKeys["support"], "team_id": nil, "name": "support", "guard_name": "web"},
	))
	check(t, db.Table("role_has_permissions").Insert(ctx,
		db.Values{"permission_id": textKeys["posts.update"], "role_id": textKeys["editor"]},
		db.Values{"permission_id": textKeys["posts.delete"], "role_id": textKeys["support"]},
	))
	check(t, db.Table("model_has_roles").Insert(ctx,
		db.Values{"role_id": textKeys["editor"], "team_id": 7, "model_type": "user", "model_id": 10},
		db.Values{"role_id": textKeys["support"], "team_id": nil, "model_type": "user", "model_id": 11},
		db.Values{"role_id": textKeys["support"], "team_id": 7, "model_type": "user", "model_id": 12},
	))
	check(t, db.Table("model_has_permissions").Insert(ctx,
		db.Values{"permission_id": textKeys["posts.delete"], "team_id": 7, "model_type": "user", "model_id": 13},
	))
}

func TestRolesKeepTheirKeysWhateverTheKeyType(t *testing.T) {
	t.Parallel()
	client := newApp(t, withConfig(func(cfg *pbac.Config) {
		cfg.Tables = pbacTables()
		cfg.Keys.Primary = pbac.KeyUUID
	}))
	ctx := client.Context()
	spatieTables(t, ctx, func(table *schema.Blueprint, name string) { table.UUID(name) })
	seedTextKeys(t, ctx)
	collapsing := options(func(o *pbac.SpatieOptions) {
		withTeams(o)
		o.CollapseDirectPermissions = true
	})

	result := must(pbac.MigrateFromSpatie(ctx, collapsing))
	if want := (pbac.SpatieResult{Permissions: 2, Roles: 2, RolePermissions: 2, RoleAssignments: 3, DirectPermissions: 1, Committed: true}); result != want {
		t.Fatalf("got %+v, want %+v", result, want)
	}

	client.AssertDatabaseHas("pbac_roles", db.Values{"id": textKeys["editor"], "name": "editor", "context_type": "team", "context_id": "7"}).
		AssertDatabaseHas("pbac_roles", db.Values{"id": textKeys["support"], "name": "support", "context_type": nil, "context_id": nil}).
		AssertDatabaseHas("pbac_roles", db.Values{"name": "support", "context_type": "team", "context_id": "7"}).
		AssertDatabaseHas("pbac_roles", db.Values{"name": "user:13:team:7", "context_type": "team", "context_id": "7"}).
		AssertDatabaseCount("pbac_roles", 4).
		AssertDatabaseHas("pbac_model_has_roles", db.Values{"role_id": textKeys["editor"], "model_type": "user", "model_id": 10}).
		AssertDatabaseHas("pbac_model_has_roles", db.Values{"role_id": textKeys["support"], "model_type": "user", "model_id": 11})

	seven := within(t, ctx, &Team{ID: 7})
	if !allows(t, seven, &User{ID: 10}, "posts.update") || !allows(t, ctx, &User{ID: 11}, "posts.delete") {
		t.Fatal("the grants and assignments followed the roles")
	}
	if !allows(t, seven, &User{ID: 12}, "posts.delete") || allows(t, ctx, &User{ID: 12}, "posts.delete") {
		t.Fatal("a global role held in team 7 counts in team 7 only")
	}
	if !allows(t, seven, &User{ID: 13}, "posts.delete") {
		t.Fatal("the direct permission survives as a role of team 7")
	}

	// A second run finds every role under the key it kept.
	must(pbac.MigrateFromSpatie(ctx, collapsing))
	client.AssertDatabaseCount("pbac_roles", 4).AssertDatabaseCount("pbac_model_has_roles", 4)
}

func TestKeysThePBACRolesCannotHoldStopARunWithTeams(t *testing.T) {
	t.Parallel()
	for name, tc := range map[string]struct {
		keys   pbac.KeyType
		source func(table *schema.Blueprint, name string)
		seed   func(t *testing.T, ctx context.Context)
		want   string
	}{
		"integer keys for UUID keys": {
			keys:   pbac.KeyUUID,
			source: func(table *schema.Blueprint, name string) { table.BigInteger(name) },
			seed:   seedTeams,
			want:   "the key 3 of the source role [editor] is not a UUID",
		},
		"UUID keys for integer keys": {
			keys:   pbac.KeyID,
			source: func(table *schema.Blueprint, name string) { table.UUID(name) },
			seed:   seedTextKeys,
			want:   "the key " + textKeys["editor"] + " of the source role [editor] is not an integer",
		},
		"UUID keys for ULID keys": {
			keys:   pbac.KeyULID,
			source: func(table *schema.Blueprint, name string) { table.UUID(name) },
			seed:   seedTextKeys,
			want:   "the key " + textKeys["editor"] + " of the source role [editor] is not a ULID",
		},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			client := newApp(t, withConfig(func(cfg *pbac.Config) {
				cfg.Tables = pbacTables()
				cfg.Keys.Primary = tc.keys
			}))
			ctx := client.Context()
			spatieTables(t, ctx, tc.source)
			tc.seed(t, ctx)

			_, err := pbac.MigrateFromSpatie(ctx, options(withTeams))

			var spatie *pbac.SpatieError
			if !errors.As(err, &spatie) || !strings.Contains(err.Error(), tc.want) {
				t.Fatalf("got %v, want an aborted run containing %q", err, tc.want)
			}
			for _, table := range pbacTableNames {
				client.AssertDatabaseEmpty(table)
			}

			// Without teams no role keeps its key, so every key type imports.
			must(pbac.MigrateFromSpatie(ctx, options(func(o *pbac.SpatieOptions) { o.Commit, o.TeamColumn = true, "" })))
			client.AssertDatabaseHas("pbac_roles", db.Values{"name": "editor", "context_type": nil})
		})
	}
}

// keysIgnoringCase makes the PBAC roles compare their keys without case, as a
// UUID column of PostgreSQL and the default collations of MySQL and MariaDB do.
func keysIgnoringCase() laraveltest.Option {
	return laraveltest.OptionFunc(func(_ testing.TB, options *laravel.Options) {
		options.Migrations = append(options.Migrations, db.Migration{
			Name: "9999_01_01_000001_compare_role_keys_without_case",
			Run: func(ctx context.Context) error {
				return schema.Alter(ctx, "pbac_roles", func(table *schema.Blueprint) {
					table.UUID("id").Collation("nocase").Change()
				})
			},
		})
	})
}

func TestARoleCopiedUnderAnotherSpellingOfItsKey(t *testing.T) {
	t.Parallel()
	upper := strings.ToUpper(textKeys["editor"])
	// Team 7's editor as an earlier run copied it, grant included, but under
	// the upper-case spelling of its key.
	setUp := func(t *testing.T, with ...laraveltest.Option) *laraveltest.Client {
		t.Helper()
		client := newApp(t, append([]laraveltest.Option{withConfig(func(cfg *pbac.Config) {
			cfg.Tables = pbacTables()
			cfg.Keys.Primary = pbac.KeyUUID
		})}, with...)...)
		ctx := client.Context()
		spatieTables(t, ctx, func(table *schema.Blueprint, name string) { table.UUID(name) })
		seedTextKeys(t, ctx)
		permission := "0190c3e2-7b3a-7cc0-8f00-0000000000c1"
		check(t, db.Table("pbac_permissions").Insert(ctx, db.Values{"id": permission, "name": "posts.update"}))
		check(t, db.Table("pbac_roles").Insert(ctx, db.Values{"id": upper, "name": "editor", "context_type": "team", "context_id": "7"}))
		check(t, db.Table("pbac_role_has_permissions").Insert(ctx, db.Values{"role_id": upper, "permission_id": permission}))

		return client
	}

	t.Run("is another role where the keys tell the spellings apart", func(t *testing.T) {
		t.Parallel()
		client := setUp(t)

		_, err := pbac.MigrateFromSpatie(client.Context(), options(withTeams))

		var spatie *pbac.SpatieError
		if want := "conflicting roles: editor"; !errors.As(err, &spatie) || !strings.Contains(err.Error(), want) {
			t.Fatalf("got %v, want an aborted run containing %q: no role has the key the source role would keep", err, want)
		}
		client.AssertDatabaseCount("pbac_roles", 1).
			AssertDatabaseCount("pbac_permissions", 1).
			AssertDatabaseCount("pbac_role_has_permissions", 1).
			AssertDatabaseEmpty("pbac_model_has_roles")
	})

	t.Run("is the same role where the keys hold the spellings equal", func(t *testing.T) {
		t.Parallel()
		client := setUp(t, keysIgnoringCase())
		ctx := client.Context()

		must(pbac.MigrateFromSpatie(ctx, options(withTeams)))

		client.AssertDatabaseHas("pbac_roles", db.Values{"id": textKeys["editor"], "name": "editor", "context_type": "team", "context_id": "7"}).
			AssertDatabaseCount("pbac_roles", 3)
		if !allows(t, within(t, ctx, &Team{ID: 7}), &User{ID: 10}, "posts.update") {
			t.Fatal("the assignment followed the role that was already there")
		}
	})
}

// A source whose key columns ignore case may spell a key one way on the role
// or permission and another way on the rows that refer to it.
func TestGrantsAndAssignmentsFollowTheKeysTheSourceHoldsEqual(t *testing.T) {
	t.Parallel()
	client := newApp(t, withConfig(func(cfg *pbac.Config) {
		cfg.Tables = pbacTables()
		cfg.Keys.Primary = pbac.KeyUUID
	}))
	ctx := client.Context()
	spatieTables(t, ctx, func(table *schema.Blueprint, name string) { table.String(name).Collation("nocase") })
	seedTextKeys(t, ctx)
	must(db.Exec(ctx, "UPDATE role_has_permissions SET role_id = UPPER(role_id)"))
	must(db.Exec(ctx, "UPDATE model_has_roles SET role_id = UPPER(role_id)"))
	// A second editor of team 7 grants the same as the first, whose grant
	// spells the permission's key the other way.
	second := "0190c3e2-7b3a-7cc0-8f00-0000000000b3"
	check(t, db.Table("roles").Insert(ctx, db.Values{"id": second, "team_id": 7, "name": "editor", "guard_name": "web"}))
	check(t, db.Table("role_has_permissions").Insert(ctx,
		db.Values{"permission_id": strings.ToUpper(textKeys["posts.update"]), "role_id": second},
	))

	result := must(pbac.MigrateFromSpatie(ctx, options(withTeams)))
	if want := (pbac.SpatieResult{Permissions: 2, Roles: 3, RolePermissions: 3, RoleAssignments: 3, Committed: true}); result != want {
		t.Fatalf("got %+v, want %+v", result, want)
	}

	// Every row names its role by the key the role itself has.
	client.AssertDatabaseHas("pbac_roles", db.Values{"id": textKeys["editor"], "name": "editor", "context_type": "team", "context_id": "7"}).
		AssertDatabaseCount("pbac_roles", 3).
		AssertDatabaseCount("pbac_role_has_permissions", 3).
		AssertDatabaseHas("pbac_model_has_roles", db.Values{"role_id": textKeys["editor"], "model_type": "user", "model_id": 10}).
		AssertDatabaseHas("pbac_model_has_roles", db.Values{"role_id": textKeys["support"], "model_type": "user", "model_id": 11}).
		AssertDatabaseCount("pbac_model_has_roles", 3)

	seven := within(t, ctx, &Team{ID: 7})
	if !allows(t, seven, &User{ID: 10}, "posts.update") || !allows(t, ctx, &User{ID: 11}, "posts.delete") {
		t.Fatal("the grants and assignments followed the roles")
	}
	if !allows(t, seven, &User{ID: 12}, "posts.delete") || allows(t, ctx, &User{ID: 12}, "posts.delete") {
		t.Fatal("a global role held in team 7 counts in team 7 only")
	}

	// A second run finds every role with the grants it expects.
	must(pbac.MigrateFromSpatie(ctx, options(withTeams)))
	client.AssertDatabaseCount("pbac_roles", 3).
		AssertDatabaseCount("pbac_role_has_permissions", 3).
		AssertDatabaseCount("pbac_model_has_roles", 3)
}

func TestDirectPermissionsCollapseIntoARolePerModel(t *testing.T) {
	t.Parallel()
	client := spatieApp(t)
	ctx := client.Context()
	seedSpatie(t, ctx)

	collapse := func(o *pbac.SpatieOptions) { o.CollapseDirectPermissions, o.Commit = true, true }
	result := must(pbac.MigrateFromSpatie(ctx, options(collapse)))

	if result.DirectPermissions != 1 {
		t.Fatalf("got %+v", result)
	}
	client.AssertDatabaseHas("pbac_roles", db.Values{"name": "user:12", "context_type": nil})
	if !allows(t, ctx, &User{ID: 12}, "posts.delete") {
		t.Fatal("the direct permission survives as a role")
	}

	// A second run finds the model's role again, and adds what it gained.
	check(t, db.Table("model_has_permissions").Insert(ctx, db.Values{"permission_id": 1, "model_type": "user", "model_id": 12}))
	must(pbac.MigrateFromSpatie(ctx, options(collapse)))
	client.AssertDatabaseCount("pbac_roles", 3)
	if !allows(t, ctx, &User{ID: 12}, "posts.update") {
		t.Fatal("the second direct permission was added to the model's role")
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

func TestADirectPermissionOfATeamBecomesARoleOfThatTeam(t *testing.T) {
	t.Parallel()
	client := spatieApp(t)
	ctx := client.Context()
	seedTeams(t, ctx)
	check(t, db.Table("model_has_permissions").Insert(ctx,
		db.Values{"permission_id": 1, "team_id": 7, "model_type": "user", "model_id": 12},
		db.Values{"permission_id": 2, "team_id": nil, "model_type": "user", "model_id": 13},
	))

	result := must(pbac.MigrateFromSpatie(ctx, options(func(o *pbac.SpatieOptions) {
		withTeams(o)
		o.CollapseDirectPermissions = true
	})))

	if result.DirectPermissions != 2 {
		t.Fatalf("got %+v", result)
	}
	client.AssertDatabaseHas("pbac_roles", db.Values{"name": "user:12:team:7", "context_type": "team", "context_id": "7"}).
		AssertDatabaseHas("pbac_roles", db.Values{"name": "user:13", "context_type": nil})
	if !allows(t, within(t, ctx, &Team{ID: 7}), &User{ID: 12}, "posts.update") || allows(t, within(t, ctx, &Team{ID: 8}), &User{ID: 12}, "posts.update") {
		t.Fatal("a direct permission of team 7 counts in team 7 only")
	}
	if !allows(t, ctx, &User{ID: 13}, "posts.delete") {
		t.Fatal("a direct permission of no team counts everywhere")
	}
}

func TestRowsWhoseSourceIsGoneAreSkipped(t *testing.T) {
	t.Parallel()
	client := spatieApp(t)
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

	ctx := spatieApp(t).Context()
	_, err = pbac.MigrateFromSpatie(ctx, options(func(o *pbac.SpatieOptions) { o.Source.Roles = "spatie_roles" }))
	if !errors.As(err, &spatie) || spatie.Error() != "Source table [spatie_roles] does not exist." {
		t.Fatalf("got %v", err)
	}
}

func TestTheCommandIsOptIn(t *testing.T) {
	t.Parallel()
	newApp(t).Command("pbac:migrate-from-spatie").AssertFailed()

	client := spatieApp(t, laraveltest.Env(map[string]string{"PBAC_ENABLE_SPATIE_MIGRATION_COMMAND": "true"}))
	ctx := client.Context()
	seedTeams(t, ctx)

	client.Command("pbac:migrate-from-spatie").
		AssertFailed().
		AssertErrorOutputContains("team-scoped rows in [roles] require -with-teams and -team-type")
	client.Command("pbac:migrate-from-spatie --with-teams --team-type=team").
		AssertSuccessful().
		AssertOutputContains("model_has_roles").
		AssertErrorOutputContains("Dry-run finished")
	client.AssertDatabaseEmpty("pbac_roles")

	client.Command("pbac:migrate-from-spatie --commit --with-teams --team-type=team").
		AssertSuccessful().
		AssertErrorOutputContains("Migration complete.")
	client.AssertDatabaseCount("pbac_roles", 4)

	client.Command("pbac:migrate-from-spatie --roles=missing").
		AssertFailed().
		AssertErrorOutputContains("Source table [missing] does not exist.")
}

func TestSpatieImportCannotReplaceAnExistingConditionalGrant(t *testing.T) {
	ctx := spatieApp(t, withConfig(func(cfg *pbac.Config) {
		cfg.Tables = pbacTables()
		cfg.Conditions = map[string]pbac.Condition{"owner": func(context.Context, any, pbac.Permission, []pbac.Target, any) (bool, error) {
			return true, nil
		}}
	})).Context()
	seedSpatie(t, ctx)
	editor := role(t, ctx, "editor", "posts.delete")
	check(t, editor.GivePermissionToWhen(ctx, "posts.update", "owner"))
	existingEditor := &User{ID: 1}
	hold(t, ctx, existingEditor, editor)

	result, err := pbac.MigrateFromSpatie(ctx, options(func(o *pbac.SpatieOptions) { o.Commit = true }))
	if err == nil || result.Committed {
		t.Fatalf("the import should reject the conditional grant, got %+v and %v", result, err)
	}
	if must(pbac.FindPermission(ctx, "tokens.create")) != nil || len(must(pbac.Roles(ctx, &User{ID: 10}))) != 0 {
		t.Fatal("the failed import left changes behind")
	}
	if !allows(t, ctx, existingEditor, "posts.update", pbac.TargetOf(&Post{ID: 1})) || allows(t, ctx, existingEditor, "posts.update") {
		t.Fatal("the failed import changed the existing grant")
	}
}
