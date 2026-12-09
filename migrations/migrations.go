// Package migrations creates the PBAC tables: roles, permissions, the grants
// that join them (role_has_permissions), the role assignments
// (model_has_roles), the policies with their permissions, and the rows that
// make concurrent role changes of one holder wait for each other
// (pbac_assignment_locks).
//
// The table names, column names and key types come from a [Schema], which
// the pbac package passes from its settings, so set them before the first
// migrate. The migrations carry the names
// 0001_01_01_000001_create_roles_table through
// 0001_01_01_000010_create_policies, which a database shared with a PHP
// application already records as run.
package migrations

import (
	"context"
	"fmt"
	"net/http"
	"strings"

	"go.laravel.com/db"
	"go.laravel.com/schema"
)

// All lists the migrations for the [DefaultSchema], in the order they run.
// The pbac package registers [For] its configured schema instead; an
// application doesn't list them itself.
var All = For(DefaultSchema())

// For returns the migrations that create the tables s describes, in the order
// they run.
func For(s Schema) []db.Migration {
	run := func(migrate func(ctx context.Context, s Schema) error) func(ctx context.Context) error {
		return func(ctx context.Context) error { return migrate(ctx, s) }
	}

	return []db.Migration{
		{Name: "0001_01_01_000001_create_roles_table", Run: run(createRolesTable)},
		{Name: "0001_01_01_000002_create_permissions_table", Run: run(createPermissionsTable)},
		{Name: "0001_01_01_000003_create_role_has_permissions_table", Run: run(createRoleHasPermissionsTable)},
		{Name: "0001_01_01_000004_create_model_has_roles_table", Run: run(createModelHasRolesTable)},
		{Name: "0001_01_01_000005_scope_role_assignments_to_contexts", Run: run(scopeRoleAssignmentsToContexts)},
		{Name: "0001_01_01_000006_add_role_inheritance", Run: run(addRoleInheritance)},
		{Name: "0001_01_01_000007_add_condition_to_role_permissions", Run: run(addConditionToRolePermissions)},
		{Name: "0001_01_01_000008_preserve_exact_model_identities", Run: run(preserveExactModelIdentities)},
		{Name: "0001_01_01_000009_create_assignment_locks", Run: run(createAssignmentLocks)},
		{Name: "0001_01_01_000010_create_policies", Run: run(createPolicies)},
	}
}

// KeyType is how a key is stored.
type KeyType string

const (
	// ID is an unsigned big integer, auto-incrementing as a primary key.
	ID KeyType = "id"
	// UUID is a UUID; new primary keys are time-ordered (version 7).
	UUID KeyType = "uuid"
	// ULID is a ULID.
	ULID KeyType = "ulid"
)

// Valid reports whether k is one of [ID], [UUID] and [ULID].
func (k KeyType) Valid() bool {
	return k == ID || k == UUID || k == ULID
}

// Tables are the package's table names.
type Tables struct {
	Roles              string
	Permissions        string
	RoleHasPermissions string
	ModelHasRoles      string
	// Policies and PolicyHasPermissions hold the policies and the permissions
	// each one names.
	Policies             string
	PolicyHasPermissions string
	// AssignmentLocks holds one row per model whose roles were changed, which
	// concurrent changes of that model's roles wait on. It holds no access
	// data.
	AssignmentLocks string
}

// Columns are the pivot and morph column names.
type Columns struct {
	// RolePivotKey references a role from the grant and assignment tables.
	RolePivotKey string
	// PermissionPivotKey references a permission from the grant table.
	PermissionPivotKey string
	// ModelMorphKey holds the key of the model a role is assigned to.
	ModelMorphKey string
	// TargetMorphKey holds the key of the model a grant targets.
	TargetMorphKey string
}

// Keys are the column types of each kind of key.
type Keys struct {
	// Primary is the type of the id of roles, permissions and policies.
	Primary KeyType
	// ModelMorph is the type of the key of the models that hold roles, such
	// as users.
	ModelMorph KeyType
	// TargetMorph is the type of the key of the models a grant targets.
	TargetMorph KeyType
}

// Upgrade is what the migration from organisation roles to contexts needs to
// know about a database that had organisations switched on. Nothing else
// reads it.
type Upgrade struct {
	// OrganisationMorphType is the morph type of the model the organisation
	// column pointed at, such as organisation. Roles that belonged to an
	// organisation become roles of that model. It has no default: the
	// migration stops before its first change while such roles exist and
	// this is empty.
	OrganisationMorphType string
	// OrganisationColumn is the former organisation column on the roles
	// table, organisation_id unless the application renamed it.
	OrganisationColumn string
}

// Schema is everything that shapes the tables. Change it before migrating:
// a later change needs a migration of the application's own.
type Schema struct {
	Tables  Tables
	Columns Columns
	Keys    Keys
	Upgrade Upgrade
}

// DefaultSchema returns the default table names, column names and key types.
func DefaultSchema() Schema {
	return Schema{
		Tables: Tables{
			Roles:                "roles",
			Permissions:          "permissions",
			RoleHasPermissions:   "role_has_permissions",
			ModelHasRoles:        "model_has_roles",
			Policies:             "policies",
			PolicyHasPermissions: "policy_has_permissions",
			AssignmentLocks:      "pbac_assignment_locks",
		},
		Columns: Columns{
			RolePivotKey:       "role_id",
			PermissionPivotKey: "permission_id",
			ModelMorphKey:      "model_id",
			TargetMorphKey:     "target_id",
		},
		Keys:    Keys{Primary: ID, ModelMorph: ID, TargetMorph: ID},
		Upgrade: Upgrade{OrganisationColumn: "organisation_id"},
	}
}

// PolicyPivotKey is the column that references a policy from the table of
// its permissions: policy_id, unless the permission column already has that
// name.
func (s Schema) PolicyPivotKey() string {
	if strings.EqualFold(s.Columns.PermissionPivotKey, "policy_id") {
		return "policy_entry_id"
	}

	return "policy_id"
}

// UpgradeError is a migration that refused to change a database, with what
// has to be done before it can run. It is returned before the migration's
// first change.
type UpgradeError struct {
	Reason string
}

func (e *UpgradeError) Error() string { return e.Reason }

// StatusCode is 500: migrating is an operator's task.
func (*UpgradeError) StatusCode() int { return http.StatusInternalServerError }

func refuse(format string, args ...any) error {
	return &UpgradeError{Reason: fmt.Sprintf(format, args...)}
}

func createRolesTable(ctx context.Context, s Schema) error {
	return createNamed(ctx, s, s.Tables.Roles, "roles_name_unique")
}

func createPermissionsTable(ctx context.Context, s Schema) error {
	return createNamed(ctx, s, s.Tables.Permissions, "permissions_name_unique")
}

// createNamed creates a table of rows with a unique name: the roles as they
// are before they get their context, and the permissions.
func createNamed(ctx context.Context, s Schema, name, unique string) error {
	err := createTable(ctx, name, []key{{name: "id", kind: s.Keys.Primary}}, func(table *schema.Blueprint) {
		primaryKey(table, s.Keys.Primary)
		table.String("name")
		timestamps(table)
		table.Unique("name").Name(unique)
	}, nil)
	d := dialect(ctx)
	if err != nil || !mysqlFamily(d) {
		return err
	}

	// The schema builder stores a timestamp as DATETIME on MySQL and MariaDB;
	// the tables an application shares with a PHP one hold TIMESTAMP.
	return exec(ctx, fmt.Sprintf(
		"ALTER TABLE %s MODIFY created_at TIMESTAMP NULL, MODIFY updated_at TIMESTAMP NULL", d.Quote(name),
	))
}

func createRoleHasPermissionsTable(ctx context.Context, s Schema) error {
	role, permission, target := s.Columns.RolePivotKey, s.Columns.PermissionPivotKey, s.Columns.TargetMorphKey
	d := db.From(ctx).Dialect()

	keys := []key{
		{name: permission, kind: s.Keys.Primary},
		{name: role, kind: s.Keys.Primary},
		{name: target, kind: s.Keys.TargetMorph, nullable: true},
	}
	err := createTable(ctx, s.Tables.RoleHasPermissions, keys, func(table *schema.Blueprint) {
		keyColumn(table, permission, s.Keys.Primary)
		keyColumn(table, role, s.Keys.Primary)
		table.String("target_type").Nullable()
		keyColumn(table, target, s.Keys.TargetMorph).Nullable()

		table.Index(role, permission).Name("role_has_permissions_role_permission_index")
		table.Index("target_type", target).Name("role_has_permissions_target_index")
	}, func(table *schema.Blueprint) {
		// A grant means nothing once its permission or role is gone. An
		// application that needs a history of grants records it before
		// deleting either.
		table.Foreign(permission).References(s.Tables.Permissions, "id").CascadeOnDelete()
		table.Foreign(role).References(s.Tables.Roles, "id").CascadeOnDelete()
	})
	if err != nil {
		return err
	}

	grants, r, p, t := d.Quote(s.Tables.RoleHasPermissions), d.Quote(role), d.Quote(permission), d.Quote(target)
	if d != db.Postgres {
		return schema.Alter(ctx, s.Tables.RoleHasPermissions, func(table *schema.Blueprint) {
			table.Unique(role, permission, "target_type", target).Name("role_has_permissions_role_permission_target_unique")
		})
	}

	// A grant for every model has NULL target columns, and NULLs never collide
	// in a unique index, so PostgreSQL gets a partial index for each kind of
	// grant, and a check that a target is whole or absent.
	return exec(ctx,
		fmt.Sprintf(
			`ALTER TABLE %[1]s ADD CONSTRAINT "role_has_permissions_target_pair_check" CHECK (("target_type" IS NULL AND %[2]s IS NULL) OR ("target_type" IS NOT NULL AND %[2]s IS NOT NULL))`,
			grants, t,
		),
		fmt.Sprintf(
			`CREATE UNIQUE INDEX "role_has_permissions_broad_unique" ON %s (%s, %s) WHERE "target_type" IS NULL AND %s IS NULL`,
			grants, r, p, t,
		),
		fmt.Sprintf(
			`CREATE UNIQUE INDEX "role_has_permissions_target_unique" ON %s (%s, %s, "target_type", %s) WHERE "target_type" IS NOT NULL AND %s IS NOT NULL`,
			grants, r, p, t, t,
		),
	)
}

func createModelHasRolesTable(ctx context.Context, s Schema) error {
	role, model := s.Columns.RolePivotKey, s.Columns.ModelMorphKey

	keys := []key{{name: role, kind: s.Keys.Primary}, {name: model, kind: s.Keys.ModelMorph}}

	return createTable(ctx, s.Tables.ModelHasRoles, keys, func(table *schema.Blueprint) {
		keyColumn(table, role, s.Keys.Primary)
		table.String("model_type")
		keyColumn(table, model, s.Keys.ModelMorph)

		table.Index("model_type", model).Name("model_has_roles_model_index")
		table.Unique(role, "model_type", model).Name("model_has_roles_role_model_unique")
	}, func(table *schema.Blueprint) {
		// The model side is polymorphic, so it has no foreign key: when a model
		// that holds roles is deleted, removing its assignments is the
		// application's job.
		table.Foreign(role).References(s.Tables.Roles, "id").CascadeOnDelete()
	})
}

// addConditionToRolePermissions adds the name of the condition a grant
// depends on.
func addConditionToRolePermissions(ctx context.Context, s Schema) error {
	if err := alignGrantConstraints(ctx, s); err != nil {
		return err
	}
	present, err := schema.HasColumn(ctx, s.Tables.RoleHasPermissions, "condition")
	if err != nil || present {
		return err
	}

	return schema.Alter(ctx, s.Tables.RoleHasPermissions, func(table *schema.Blueprint) {
		table.String("condition").Nullable()
	})
}

// alignGrantConstraints gives a grants table that version 0.1 of this package
// created the constraints the table has when it is created now. That version
// added the check on the target columns on every database and the partial
// indexes on SQLite as well, which left two schemas per database, depending
// on what had created the table.
func alignGrantConstraints(ctx context.Context, s Schema) error {
	const check = "role_has_permissions_target_pair_check"
	grants, d := s.Tables.RoleHasPermissions, dialect(ctx)
	if d == db.Postgres {
		return nil
	}

	partial, err := schema.HasIndex(ctx, grants, "role_has_permissions_broad_unique")
	if err != nil {
		return err
	}
	if partial {
		if err := exec(ctx,
			"DROP INDEX "+d.Quote("role_has_permissions_broad_unique"),
			"DROP INDEX "+d.Quote("role_has_permissions_target_unique"),
		); err != nil {
			return err
		}
	}
	if err := addIndexIfMissing(ctx, grants, "role_has_permissions_role_permission_target_unique", func(table *schema.Blueprint) {
		table.Unique(s.Columns.RolePivotKey, s.Columns.PermissionPivotKey, "target_type", s.Columns.TargetMorphKey).
			Name("role_has_permissions_role_permission_target_unique")
	}); err != nil {
		return err
	}

	query, args := "SELECT COUNT(*) FROM sqlite_master WHERE type = 'table' AND name = ? AND sql LIKE ?", []any{grants, "%" + check + "%"}
	if mysqlFamily(d) {
		query = `SELECT COUNT(*) FROM information_schema.TABLE_CONSTRAINTS
			WHERE CONSTRAINT_SCHEMA = DATABASE() AND TABLE_NAME = ? AND CONSTRAINT_NAME = ? AND CONSTRAINT_TYPE = 'CHECK'`
		args = []any{grants, check}
	}
	checked, err := db.SelectOne[int](ctx, query, args...)
	if err != nil || checked == 0 {
		return err
	}

	return schema.Alter(ctx, grants, func(table *schema.Blueprint) { table.DropCheck(check) })
}

func createAssignmentLocks(ctx context.Context, s Schema) error {
	return newTable{
		name:    s.Tables.AssignmentLocks,
		columns: []string{"holder"},
		define: func(table *schema.Blueprint) {
			table.Char("holder").Length(64).Primary()
		},
	}.create(ctx)
}

// timestamps adds created_at and updated_at with whole seconds, whatever
// precision the connection is set to, so the columns are the same in every
// application that shares the tables.
func timestamps(table *schema.Blueprint) {
	table.Timestamp("created_at").Precision(0).Nullable()
	table.Timestamp("updated_at").Precision(0).Nullable()
}

// primaryKey adds the id primary key in the column type kind stores.
func primaryKey(table *schema.Blueprint, kind KeyType) {
	switch kind {
	case UUID:
		table.UUID("id").Primary()
	case ULID:
		table.ULID("id").Primary()
	default:
		table.ID()
	}
}

// keyColumn adds a column holding a key of kind.
func keyColumn(table *schema.Blueprint, name string, kind KeyType) *db.Column {
	switch kind {
	case UUID:
		return table.UUID(name)
	case ULID:
		return table.ULID(name)
	default:
		return table.BigInteger(name).Unsigned()
	}
}
