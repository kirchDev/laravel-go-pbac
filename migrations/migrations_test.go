package migrations_test

import (
	"context"
	"errors"
	"fmt"
	"path/filepath"
	"reflect"
	"slices"
	"strings"
	"testing"

	"go.laravel.com/db"
	"go.laravel.com/db/sqlite"
	"go.laravel.com/schema"

	"github.com/kirchDev/laravel-go-pbac/migrations"
)

// open returns a context on an empty SQLite database of its own.
func open(t *testing.T) context.Context {
	t.Helper()
	conn, err := db.Open(db.Config{URL: "sqlite:" + filepath.Join(t.TempDir(), "pbac.sqlite")}, sqlite.Driver)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = conn.Close() })

	return conn.Context(t.Context())
}

// migrate runs the migrations from the one numbered first on.
func migrate(ctx context.Context, s migrations.Schema, first int) error {
	_, err := db.Migrator{DB: db.From(ctx), Migrations: migrations.For(s)[first-1:]}.Migrate(ctx)

	return err
}

func run(t *testing.T, ctx context.Context, statements ...string) {
	t.Helper()
	for _, statement := range statements {
		if _, err := db.Exec(ctx, statement); err != nil {
			t.Fatalf("%s: %v", statement, err)
		}
	}
}

// The tables as version 0.1 of this package created them on SQLite, and as
// laravel-pbac 0.7 did, which differ in the indexes of roles and grants.
var (
	permissionsAndAssignments = []string{
		`CREATE TABLE permissions (id integer primary key autoincrement not null, name varchar not null, created_at datetime, updated_at datetime)`,
		`CREATE UNIQUE INDEX permissions_name_unique ON permissions (name)`,
		`CREATE TABLE model_has_roles (role_id integer not null, model_type varchar not null, model_id integer not null,
			foreign key(role_id) references roles(id) on delete cascade)`,
		`CREATE INDEX model_has_roles_model_index ON model_has_roles (model_type, model_id)`,
		`CREATE UNIQUE INDEX model_has_roles_role_model_unique ON model_has_roles (role_id, model_type, model_id)`,
	}
	grantsColumns = `permission_id integer not null, role_id integer not null, target_type varchar, target_id integer,
		foreign key(permission_id) references permissions(id) on delete cascade, foreign key(role_id) references roles(id) on delete cascade`
	grantsIndexes = []string{
		`CREATE INDEX role_has_permissions_role_permission_index ON role_has_permissions (role_id, permission_id)`,
		`CREATE INDEX role_has_permissions_target_index ON role_has_permissions (target_type, target_id)`,
	}

	goGrants = append([]string{
		`CREATE TABLE role_has_permissions (` + grantsColumns + `, constraint role_has_permissions_target_pair_check
			check ((target_type IS NULL AND "target_id" IS NULL) OR (target_type IS NOT NULL AND "target_id" IS NOT NULL)))`,
		`CREATE UNIQUE INDEX role_has_permissions_broad_unique ON role_has_permissions (role_id, permission_id) WHERE target_type IS NULL AND target_id IS NULL`,
		`CREATE UNIQUE INDEX role_has_permissions_target_unique ON role_has_permissions (role_id, permission_id, target_type, target_id) WHERE target_type IS NOT NULL AND target_id IS NOT NULL`,
	}, grantsIndexes...)
	phpGrants = append([]string{
		`CREATE TABLE role_has_permissions (` + grantsColumns + `)`,
		`CREATE UNIQUE INDEX role_has_permissions_role_permission_target_unique ON role_has_permissions (role_id, permission_id, target_type, target_id)`,
	}, grantsIndexes...)

	plainRoles = []string{
		`CREATE TABLE roles (id integer primary key autoincrement not null, name varchar not null, created_at datetime, updated_at datetime)`,
		`CREATE UNIQUE INDEX roles_name_unique ON roles (name)`,
	}
)

func organisationRoles(column string) string {
	return `CREATE TABLE roles (id integer primary key autoincrement not null, ` + column + ` integer, name varchar not null, created_at datetime, updated_at datetime)`
}

func goOrganisationRoles(column string) []string {
	return []string{
		organisationRoles(column),
		`CREATE INDEX roles_organisation_foreign_key_index ON roles (` + column + `)`,
		`CREATE UNIQUE INDEX roles_global_name_unique ON roles (name) WHERE ` + column + ` IS NULL`,
		`CREATE UNIQUE INDEX roles_organisation_name_unique ON roles (` + column + `, name) WHERE ` + column + ` IS NOT NULL`,
	}
}

func phpOrganisationRoles(column string) []string {
	return []string{
		organisationRoles(column),
		`CREATE INDEX roles_organisation_foreign_key_index ON roles (` + column + `)`,
		`CREATE UNIQUE INDEX roles_name_unique ON roles (` + column + `, name)`,
	}
}

var legacyRows = []string{
	`INSERT INTO roles (id, organisation_id, name) VALUES (1, NULL, 'support'), (2, 5, 'owner'), (4, 6, 'owner'), (9, 5, 'support')`,
	`INSERT INTO permissions (id, name) VALUES (1, 'posts.update'), (2, 'tickets.view')`,
	`INSERT INTO role_has_permissions (permission_id, role_id, target_type, target_id) VALUES (2, 1, NULL, NULL), (1, 2, NULL, NULL), (1, 4, 'post', 3)`,
	`INSERT INTO model_has_roles (role_id, model_type, model_id) VALUES (1, 'user', 1), (2, 'user', 1), (4, 'user', 2)`,
}

// shape describes every table of the package: its columns in order, its
// indexes and its foreign keys.
func shape(t *testing.T, ctx context.Context) map[string][]string {
	t.Helper()
	s := migrations.DefaultSchema()
	tables := map[string][]string{}
	for _, table := range []string{
		s.Tables.Roles, s.Tables.Permissions, s.Tables.RoleHasPermissions, s.Tables.ModelHasRoles,
		s.Tables.Policies, s.Tables.PolicyHasPermissions, s.Tables.AssignmentLocks,
	} {
		columns, err := schema.Columns(ctx, table)
		if err != nil {
			t.Fatal(err)
		}
		for _, column := range columns {
			tables[table] = append(tables[table], fmt.Sprintf("column %s %s nullable=%t", column.Name, strings.ToLower(column.Type), column.Nullable))
		}
		indexes, err := schema.Indexes(ctx, table)
		if err != nil {
			t.Fatal(err)
		}
		var rest []string
		for _, index := range indexes {
			rest = append(rest, fmt.Sprintf("index %s %v unique=%t", index.Name, index.Columns, index.Unique))
		}
		keys, err := schema.ForeignKeys(ctx, table)
		if err != nil {
			t.Fatal(err)
		}
		for _, key := range keys {
			rest = append(rest, fmt.Sprintf("foreign key %v -> %s%v on delete %s", key.Columns, key.ForeignTable, key.ForeignColumns, key.OnDelete))
		}
		slices.Sort(rest)
		tables[table] = append(tables[table], rest...)
	}

	return tables
}

// fresh is the shape of a database the migrations created from nothing.
func fresh(t *testing.T) map[string][]string {
	t.Helper()
	ctx := open(t)
	if err := migrate(ctx, migrations.DefaultSchema(), 1); err != nil {
		t.Fatal(err)
	}

	return shape(t, ctx)
}

func assertSameShape(t *testing.T, got, want map[string][]string) {
	t.Helper()
	for table := range want {
		if !reflect.DeepEqual(got[table], want[table]) {
			t.Errorf("%s:\n got  %s\n want %s", table, strings.Join(got[table], "\n      "), strings.Join(want[table], "\n      "))
		}
	}
}

func TestThePackageRegistersTheTenSharedNames(t *testing.T) {
	t.Parallel()
	want := []string{
		"0001_01_01_000001_create_roles_table",
		"0001_01_01_000002_create_permissions_table",
		"0001_01_01_000003_create_role_has_permissions_table",
		"0001_01_01_000004_create_model_has_roles_table",
		"0001_01_01_000005_scope_role_assignments_to_contexts",
		"0001_01_01_000006_add_role_inheritance",
		"0001_01_01_000007_add_condition_to_role_permissions",
		"0001_01_01_000008_preserve_exact_model_identities",
		"0001_01_01_000009_create_assignment_locks",
		"0001_01_01_000010_create_policies",
	}
	var got []string
	for _, migration := range migrations.All {
		got = append(got, migration.Name)
	}
	if !slices.Equal(got, want) {
		t.Fatalf("got %v, want %v", got, want)
	}
}

func TestAFreshDatabaseGetsTheWholeSchema(t *testing.T) {
	t.Parallel()
	want := map[string][]string{
		"roles": {
			"column id integer nullable=false",
			"column name varchar nullable=false",
			"column created_at datetime nullable=true",
			"column updated_at datetime nullable=true",
			"column context_type varchar nullable=true",
			"column context_id varchar(191) nullable=true",
			"index primary [id] unique=true",
			"index roles_global_name_unique [name] unique=true",
			"index roles_name_context_unique [name context_type context_id] unique=true",
		},
		"role_has_permissions": {
			"column permission_id integer nullable=false",
			"column role_id integer nullable=false",
			"column target_type varchar nullable=true",
			"column target_id integer nullable=true",
			"column condition varchar nullable=true",
			"foreign key [permission_id] -> permissions[id] on delete cascade",
			"foreign key [role_id] -> roles[id] on delete cascade",
			"index role_has_permissions_role_permission_index [role_id permission_id] unique=false",
			"index role_has_permissions_role_permission_target_unique [role_id permission_id target_type target_id] unique=true",
			"index role_has_permissions_target_index [target_type target_id] unique=false",
		},
		"model_has_roles": {
			"column role_id integer nullable=false",
			"column model_type varchar nullable=false",
			"column model_id integer nullable=false",
			"column only_for_role_id integer nullable=true",
			"foreign key [only_for_role_id] -> roles[id] on delete cascade",
			"foreign key [role_id] -> roles[id] on delete cascade",
			"index model_has_roles_model_index [model_type model_id] unique=false",
			"index model_has_roles_restricted_unique [role_id model_type model_id only_for_role_id] unique=true",
			"index model_has_roles_unrestricted_unique [role_id model_type model_id] unique=true",
		},
		"policies": {
			"column id integer nullable=false",
			"column name varchar nullable=false",
			"column applies_to varchar nullable=false",
			"column all_permissions tinyint(1) nullable=false",
			"column enabled tinyint(1) nullable=false",
			"column context_type varchar nullable=true",
			"column context_id varchar nullable=true",
			"index pbac_policy_context_index [context_type context_id] unique=false",
			"index primary [id] unique=true",
		},
		"policy_has_permissions": {
			"column policy_id integer nullable=false",
			"column permission_id integer nullable=false",
			"foreign key [permission_id] -> permissions[id] on delete cascade",
			"foreign key [policy_id] -> policies[id] on delete cascade",
			"index sqlite_autoindex_policy_has_permissions_1 [policy_id permission_id] unique=true",
		},
		"pbac_assignment_locks": {
			"column holder varchar nullable=false",
			"index sqlite_autoindex_pbac_assignment_locks_1 [holder] unique=true",
		},
	}

	assertSameShape(t, fresh(t), want)
}

func TestOrganisationRolesBecomeRolesOfTheirModel(t *testing.T) {
	t.Parallel()
	want := fresh(t)

	for name, legacy := range map[string][]string{
		"created by version 0.1 of this package": slices.Concat(goOrganisationRoles("organisation_id"), permissionsAndAssignments, goGrants),
		"created by laravel-pbac 0.7":            slices.Concat(phpOrganisationRoles("organisation_id"), permissionsAndAssignments, phpGrants),
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			ctx := open(t)
			run(t, ctx, legacy...)
			run(t, ctx, legacyRows...)
			s := migrations.DefaultSchema()
			s.Upgrade.OrganisationMorphType = "organisation"

			if err := migrate(ctx, s, 5); err != nil {
				t.Fatal(err)
			}

			type role struct {
				ID          int64   `db:"id"`
				Name        string  `db:"name"`
				ContextType *string `db:"context_type"`
				ContextID   *string `db:"context_id"`
			}
			roles, err := db.Table("roles").OrderBy("id").Get[role](ctx)
			if err != nil {
				t.Fatal(err)
			}
			var got []string
			for _, r := range roles {
				place := "global"
				if r.ContextType != nil {
					place = *r.ContextType + ":" + *r.ContextID
				}
				got = append(got, fmt.Sprintf("%d %s %s", r.ID, r.Name, place))
			}
			if want := []string{"1 support global", "2 owner organisation:5", "4 owner organisation:6", "9 support organisation:5"}; !slices.Equal(got, want) {
				t.Fatalf("got %v, want %v: every role keeps its id and its name", got, want)
			}

			for _, kept := range []struct {
				table string
				row   db.Values
			}{
				{"role_has_permissions", db.Values{"role_id": 1, "permission_id": 2}},
				{"role_has_permissions", db.Values{"role_id": 2, "permission_id": 1}},
				{"role_has_permissions", db.Values{"role_id": 4, "permission_id": 1, "target_type": "post", "target_id": 3}},
				{"model_has_roles", db.Values{"role_id": 1, "model_type": "user", "model_id": 1}},
				{"model_has_roles", db.Values{"role_id": 2, "model_type": "user", "model_id": 1}},
				{"model_has_roles", db.Values{"role_id": 4, "model_type": "user", "model_id": 2}},
			} {
				query := db.Table(kept.table)
				for column, value := range kept.row {
					query = query.WhereEq(column, value)
				}
				if found, err := query.Exists(ctx); err != nil || !found {
					t.Errorf("%s lost %v (%v)", kept.table, kept.row, err)
				}
			}
			for table, count := range map[string]int{"role_has_permissions": 3, "model_has_roles": 3} {
				if got, err := db.Table(table).Count(ctx); err != nil || got != count {
					t.Errorf("%s has %d rows (%v), want %d", table, got, err, count)
				}
			}

			assertSameShape(t, shape(t, ctx), want)
		})
	}
}

func TestADatabaseWithoutOrganisationsIsUpgraded(t *testing.T) {
	t.Parallel()
	want := fresh(t)

	for name, legacy := range map[string][]string{
		"created by version 0.1 of this package":    slices.Concat(plainRoles, permissionsAndAssignments, goGrants),
		"created by laravel-pbac 0.7":               slices.Concat(plainRoles, permissionsAndAssignments, phpGrants),
		"with organisations on, but no role in one": slices.Concat(goOrganisationRoles("organisation_id"), permissionsAndAssignments, goGrants),
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			ctx := open(t)
			run(t, ctx, legacy...)
			run(t, ctx, `INSERT INTO roles (id, name) VALUES (3, 'support')`,
				`INSERT INTO model_has_roles (role_id, model_type, model_id) VALUES (3, 'user', 1)`)

			if err := migrate(ctx, migrations.DefaultSchema(), 5); err != nil {
				t.Fatal(err)
			}

			assertSameShape(t, shape(t, ctx), want)
			if found, err := db.Table("model_has_roles").WhereEq("role_id", 3).Exists(ctx); err != nil || !found {
				t.Fatalf("the assignment of role 3 is gone (%v)", err)
			}
		})
	}
}

func TestTheUpgradeStopsBeforeItChangesAnything(t *testing.T) {
	t.Parallel()
	organisations := slices.Concat(phpOrganisationRoles("organisation_id"), permissionsAndAssignments, phpGrants)

	for name, tc := range map[string]struct {
		legacy []string
		rows   []string
		change func(s *migrations.Schema)
		want   string
	}{
		"organisation roles without a named model": {
			legacy: organisations,
			rows:   legacyRows,
			want:   "Schema.Upgrade.OrganisationMorphType",
		},
		"a former organisation column under another name": {
			legacy: slices.Concat(goOrganisationRoles("tenant_id"), permissionsAndAssignments, goGrants),
			change: func(s *migrations.Schema) { s.Upgrade.OrganisationMorphType = "tenant" },
			want:   "Schema.Upgrade.OrganisationColumn",
		},
		"global roles that share a name": {
			legacy: organisations,
			rows:   []string{`INSERT INTO roles (organisation_id, name) VALUES (NULL, 'support'), (NULL, 'support'), (NULL, 'owner'), (1, 'owner')`},
			change: func(s *migrations.Schema) { s.Upgrade.OrganisationMorphType = "organisation" },
			want:   "global roles share a name, rename or merge them before migrating: support",
		},
		"filled context columns on the assignments": {
			legacy: slices.Concat(plainRoles, permissionsAndAssignments, phpGrants, []string{
				`DROP INDEX model_has_roles_role_model_unique`,
				`ALTER TABLE model_has_roles ADD COLUMN context_type varchar`,
				`ALTER TABLE model_has_roles ADD COLUMN context_id varchar`,
			}),
			rows: []string{
				`INSERT INTO roles (id, name) VALUES (1, 'support')`,
				`INSERT INTO model_has_roles (role_id, model_type, model_id, context_type, context_id) VALUES (1, 'user', 1, 'team', '7')`,
			},
			want: "context columns with values from a development version",
		},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			ctx := open(t)
			run(t, ctx, tc.legacy...)
			run(t, ctx, tc.rows...)
			before := shape(t, ctx)
			s := migrations.DefaultSchema()
			if tc.change != nil {
				tc.change(&s)
			}

			err := migrate(ctx, s, 5)
			var refused *migrations.UpgradeError
			if !errors.As(err, &refused) || !strings.Contains(err.Error(), tc.want) || refused.StatusCode() != 500 {
				t.Fatalf("got %v, want a refusal containing %q", err, tc.want)
			}
			assertSameShape(t, shape(t, ctx), before)
			if applied, err := db.Table("migrations").Count(ctx); err != nil || applied != 0 {
				t.Fatalf("%d migrations are recorded as run (%v), want none", applied, err)
			}
		})
	}
}

func TestARenamedOrganisationColumnIsConvertedOnceItIsNamed(t *testing.T) {
	t.Parallel()
	want := fresh(t)

	for name, column := range map[string]string{"a name of its own": "tenant_id", "the name of a context column": "context_id"} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			ctx := open(t)
			run(t, ctx, slices.Concat(phpOrganisationRoles(column), permissionsAndAssignments, phpGrants)...)
			run(t, ctx, `INSERT INTO roles (id, `+column+`, name) VALUES (1, NULL, 'support'), (2, 5, 'owner')`)
			s := migrations.DefaultSchema()
			s.Upgrade = migrations.Upgrade{OrganisationMorphType: "tenant", OrganisationColumn: column}

			if err := migrate(ctx, s, 5); err != nil {
				t.Fatal(err)
			}

			assertSameShape(t, shape(t, ctx), want)
			if found, err := db.Table("roles").WhereEq("id", 2).WhereEq("context_type", "tenant").WhereEq("context_id", "5").Exists(ctx); err != nil || !found {
				t.Fatalf("role 2 is not a role of tenant 5 (%v)", err)
			}
		})
	}
}

func TestAnInterruptedUpgradeCanBeRunAgain(t *testing.T) {
	t.Parallel()
	want := fresh(t)

	// Each list is what a run had already done when it stopped, on a database
	// that commits every schema statement on its own.
	for name, done := range map[string][]string{
		"after adding the first context column": {
			`ALTER TABLE roles ADD COLUMN context_type VARCHAR NULL`,
		},
		"after converting the roles": {
			`ALTER TABLE roles ADD COLUMN context_type VARCHAR NULL`,
			`ALTER TABLE roles ADD COLUMN context_id VARCHAR(191) NULL CHECK ((context_type IS NULL) = (context_id IS NULL))`,
			`UPDATE roles SET context_type = 'organisation', context_id = organisation_id WHERE organisation_id IS NOT NULL`,
			`CREATE UNIQUE INDEX roles_name_context_unique ON roles (name, context_type, context_id)`,
		},
		"after removing the organisation column": {
			`ALTER TABLE roles ADD COLUMN context_type VARCHAR NULL`,
			`ALTER TABLE roles ADD COLUMN context_id VARCHAR(191) NULL CHECK ((context_type IS NULL) = (context_id IS NULL))`,
			`UPDATE roles SET context_type = 'organisation', context_id = organisation_id WHERE organisation_id IS NOT NULL`,
			`CREATE UNIQUE INDEX roles_name_context_unique ON roles (name, context_type, context_id)`,
			`DROP INDEX roles_name_unique`,
			`DROP INDEX roles_organisation_foreign_key_index`,
			`ALTER TABLE roles DROP COLUMN organisation_id`,
		},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			ctx := open(t)
			run(t, ctx, slices.Concat(phpOrganisationRoles("organisation_id"), permissionsAndAssignments, phpGrants)...)
			run(t, ctx, legacyRows...)
			run(t, ctx, done...)
			s := migrations.DefaultSchema()
			s.Upgrade.OrganisationMorphType = "organisation"

			if err := migrate(ctx, s, 5); err != nil {
				t.Fatal(err)
			}

			assertSameShape(t, shape(t, ctx), want)
			if found, err := db.Table("roles").WhereEq("id", 4).WhereEq("context_type", "organisation").WhereEq("context_id", "6").Exists(ctx); err != nil || !found {
				t.Fatalf("role 4 is not a role of organisation 6 (%v)", err)
			}
		})
	}
}

// A step that stopped on a database that commits every schema statement on
// its own: the statements bring a finished upgrade back to what the stopped
// run had done, and forgotten names the migrations it had not recorded yet.
func TestAnUpgradeInterruptedInALaterStepCanBeRunAgain(t *testing.T) {
	t.Parallel()
	want := fresh(t)
	const locks, policies = "0001_01_01_000009_create_assignment_locks", "0001_01_01_000010_create_policies"

	for name, tc := range map[string]struct {
		before    []string
		undone    []string
		forgotten []string
	}{
		"after removing the first leftover context column of the assignments": {
			before: []string{
				`DROP INDEX model_has_roles_role_model_unique`,
				`ALTER TABLE model_has_roles ADD COLUMN context_id varchar`,
			},
		},
		"after creating the table of the assignment locks": {
			undone:    []string{`DROP TABLE policy_has_permissions`, `DROP TABLE policies`},
			forgotten: []string{locks, policies},
		},
		"after creating the policies without their index": {
			undone:    []string{`DROP TABLE policy_has_permissions`, `DROP INDEX pbac_policy_context_index`},
			forgotten: []string{policies},
		},
		"after creating the policies' permissions without their foreign keys": {
			undone: []string{
				`DROP TABLE policy_has_permissions`,
				`CREATE TABLE policy_has_permissions (policy_id integer not null, permission_id integer not null, primary key (policy_id, permission_id))`,
			},
			forgotten: []string{policies},
		},
		"after creating the policies' permissions with one foreign key": {
			undone: []string{
				`DROP TABLE policy_has_permissions`,
				`CREATE TABLE policy_has_permissions (policy_id integer not null, permission_id integer not null,
					foreign key(policy_id) references policies(id) on delete cascade, primary key (policy_id, permission_id))`,
			},
			forgotten: []string{policies},
		},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			ctx := open(t)
			run(t, ctx, slices.Concat(plainRoles, permissionsAndAssignments, phpGrants)...)
			run(t, ctx, `INSERT INTO roles (id, name) VALUES (3, 'support')`,
				`INSERT INTO model_has_roles (role_id, model_type, model_id) VALUES (3, 'user', 1)`)
			run(t, ctx, tc.before...)
			if len(tc.undone)+len(tc.forgotten) > 0 {
				if err := migrate(ctx, migrations.DefaultSchema(), 5); err != nil {
					t.Fatal(err)
				}
				run(t, ctx, tc.undone...)
				if _, err := db.Table("migrations").WhereIn("migration", tc.forgotten).Delete(ctx); err != nil {
					t.Fatal(err)
				}
			}

			if err := migrate(ctx, migrations.DefaultSchema(), 5); err != nil {
				t.Fatal(err)
			}

			assertSameShape(t, shape(t, ctx), want)
			if recorded, err := db.Table("migrations").Count(ctx); err != nil || recorded != 6 {
				t.Fatalf("%d migrations are recorded as run (%v), want the six of the upgrade", recorded, err)
			}
			if found, err := db.Table("model_has_roles").WhereEq("role_id", 3).Exists(ctx); err != nil || !found {
				t.Fatalf("the assignment of role 3 is gone (%v)", err)
			}
		})
	}
}

func TestATableOfTheApplicationIsNotTakenForAnInterruptedRun(t *testing.T) {
	t.Parallel()
	ctx := open(t)
	run(t, ctx, slices.Concat(plainRoles, permissionsAndAssignments, phpGrants)...)
	// It has the columns the policies' index needs, so only its other columns
	// tell it from a table this migration started.
	run(t, ctx, `CREATE TABLE policies (id integer primary key autoincrement not null, holder varchar not null,
		context_type varchar, context_id varchar)`)
	before := shape(t, ctx)["policies"]

	err := migrate(ctx, migrations.DefaultSchema(), 5)
	if err == nil || !strings.Contains(err.Error(), "0001_01_01_000010_create_policies") {
		t.Fatalf("got %v, want the policies migration to fail on the application's table", err)
	}
	if got := shape(t, ctx)["policies"]; !slices.Equal(got, before) {
		t.Fatalf("the application's table changed:\n got  %v\n want %v", got, before)
	}
}

// Not parallel: it replaces the version the migrations read from the server.
func TestAnOldSQLiteRefusesBeforeAnAssignmentColumnHasToGo(t *testing.T) {
	migrations.StubServerVersion(t, 3, 34, 1)
	ctx := open(t)
	run(t, ctx, slices.Concat(plainRoles, permissionsAndAssignments, phpGrants, []string{
		`DROP INDEX model_has_roles_role_model_unique`,
		`ALTER TABLE model_has_roles ADD COLUMN context_type varchar`,
		`ALTER TABLE model_has_roles ADD COLUMN context_id varchar`,
	})...)
	before := shape(t, ctx)

	err := migrate(ctx, migrations.DefaultSchema(), 5)
	var refused *migrations.UpgradeError
	if !errors.As(err, &refused) || !strings.Contains(err.Error(), "upgrade SQLite to 3.35 or later") || !strings.Contains(err.Error(), "model_has_roles") {
		t.Fatalf("got %v, want a refusal that names SQLite 3.35 and the assignments", err)
	}
	assertSameShape(t, shape(t, ctx), before)
	if applied, err := db.Table("migrations").Count(ctx); err != nil || applied != 0 {
		t.Fatalf("%d migrations are recorded as run (%v), want none", applied, err)
	}
}
