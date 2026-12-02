// Package migrations creates the PBAC tables: roles, permissions, the grants
// that join them (role_has_permissions) and the role assignments
// (model_has_roles).
//
// The table names, column names and key types come from a [Schema], which
// the pbac package passes from its settings, so set them before the first
// migrate. The migrations carry the names
// 0001_01_01_000001_create_roles_table through
// 0001_01_01_000004_create_model_has_roles_table, which a database shared with
// a PHP application already records as run.
package migrations

import (
	"context"
	"fmt"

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
	run := func(create func(ctx context.Context, s Schema) error) func(ctx context.Context) error {
		return func(ctx context.Context) error { return create(ctx, s) }
	}

	return []db.Migration{
		{Name: "0001_01_01_000001_create_roles_table", Run: run(createRolesTable)},
		{Name: "0001_01_01_000002_create_permissions_table", Run: run(createPermissionsTable)},
		{Name: "0001_01_01_000003_create_role_has_permissions_table", Run: run(createRoleHasPermissionsTable)},
		{Name: "0001_01_01_000004_create_model_has_roles_table", Run: run(createModelHasRolesTable)},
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
}

// Columns are the pivot, morph and organisation column names.
type Columns struct {
	// RolePivotKey references a role from the grant and assignment tables.
	RolePivotKey string
	// PermissionPivotKey references a permission from the grant table.
	PermissionPivotKey string
	// ModelMorphKey holds the key of the model a role is assigned to.
	ModelMorphKey string
	// TargetMorphKey holds the key of the model a grant targets.
	TargetMorphKey string
	// OrganisationForeignKey binds a role to an organisation.
	OrganisationForeignKey string
}

// Keys are the column types of each kind of key.
type Keys struct {
	// Primary is the type of the id of roles and permissions.
	Primary KeyType
	// ModelMorph is the type of the key of the models that hold roles, such
	// as users.
	ModelMorph KeyType
	// TargetMorph is the type of the key of the models a grant targets.
	TargetMorph KeyType
	// Organisation is the type of an organisation's key.
	Organisation KeyType
}

// Schema is everything that shapes the tables. Change it before migrating:
// a later change needs a migration of the application's own.
type Schema struct {
	Tables  Tables
	Columns Columns
	Keys    Keys
	// OrganisationEnabled adds the organisation column to the roles table
	// and lets roles belong to an organisation; a role without one is global.
	OrganisationEnabled bool
}

// DefaultSchema returns the default table names, column names and key types.
func DefaultSchema() Schema {
	return Schema{
		Tables: Tables{
			Roles:              "roles",
			Permissions:        "permissions",
			RoleHasPermissions: "role_has_permissions",
			ModelHasRoles:      "model_has_roles",
		},
		Columns: Columns{
			RolePivotKey:           "role_id",
			PermissionPivotKey:     "permission_id",
			ModelMorphKey:          "model_id",
			TargetMorphKey:         "target_id",
			OrganisationForeignKey: "organisation_id",
		},
		Keys: Keys{Primary: ID, ModelMorph: ID, TargetMorph: ID, Organisation: ID},
	}
}

func createRolesTable(ctx context.Context, s Schema) error {
	organisation := s.Columns.OrganisationForeignKey

	err := schema.Create(ctx, s.Tables.Roles, func(table *schema.Blueprint) {
		primaryKey(table, s.Keys.Primary)
		if s.OrganisationEnabled {
			keyColumn(table, organisation, s.Keys.Organisation).Nullable()
			table.Index(organisation).Name("roles_organisation_foreign_key_index")
		}
		table.String("name")
		table.Timestamps()
		if !s.OrganisationEnabled {
			table.Unique("name").Name("roles_name_unique")
		}
	})
	if err != nil || !s.OrganisationEnabled {
		return err
	}

	// NULL never equals NULL in a unique index, so a composite index on
	// (organisation, name) would let two global roles share a name. A partial
	// index per scope closes that gap where the database supports one.
	d := db.From(ctx).Dialect()
	roles, org := d.Quote(s.Tables.Roles), d.Quote(organisation)
	if !partialIndexes(d) {
		return exec(ctx, fmt.Sprintf("CREATE UNIQUE INDEX roles_name_unique ON %s (%s, name)", roles, org))
	}

	return exec(ctx,
		fmt.Sprintf("CREATE UNIQUE INDEX roles_global_name_unique ON %s (name) WHERE %s IS NULL", roles, org),
		fmt.Sprintf("CREATE UNIQUE INDEX roles_organisation_name_unique ON %s (%s, name) WHERE %s IS NOT NULL", roles, org, org),
	)
}

func createPermissionsTable(ctx context.Context, s Schema) error {

	return schema.Create(ctx, s.Tables.Permissions, func(table *schema.Blueprint) {
		primaryKey(table, s.Keys.Primary)
		table.String("name")
		table.Timestamps()
		table.Unique("name").Name("permissions_name_unique")
	})
}

func createRoleHasPermissionsTable(ctx context.Context, s Schema) error {
	role, permission, target := s.Columns.RolePivotKey, s.Columns.PermissionPivotKey, s.Columns.TargetMorphKey
	d := db.From(ctx).Dialect()

	err := schema.Create(ctx, s.Tables.RoleHasPermissions, func(table *schema.Blueprint) {
		keyColumn(table, permission, s.Keys.Primary)
		keyColumn(table, role, s.Keys.Primary)
		table.String("target_type").Nullable()
		keyColumn(table, target, s.Keys.TargetMorph).Nullable()

		// A grant means nothing once its permission or role is gone. An
		// application that needs a history of grants records it before
		// deleting either.
		table.Foreign(permission).References(s.Tables.Permissions, "id").CascadeOnDelete()
		table.Foreign(role).References(s.Tables.Roles, "id").CascadeOnDelete()

		table.Index(role, permission).Name("role_has_permissions_role_permission_index")
		table.Index("target_type", target).Name("role_has_permissions_target_index")

		// A grant targets a model with both columns or with neither; half a
		// target would match no model and still look like a targeted grant.
		t := d.Quote(target)
		table.Check("role_has_permissions_target_pair_check", fmt.Sprintf(
			"(target_type IS NULL AND %[1]s IS NULL) OR (target_type IS NOT NULL AND %[1]s IS NOT NULL)", t,
		))
	})
	if err != nil {
		return err
	}

	// A grant for every model has NULL target columns, and NULLs never collide
	// in a unique index, so it needs a partial index of its own where the
	// database supports one.
	grants, r, p, t := d.Quote(s.Tables.RoleHasPermissions), d.Quote(role), d.Quote(permission), d.Quote(target)
	if !partialIndexes(d) {
		return exec(ctx, fmt.Sprintf(
			"CREATE UNIQUE INDEX role_has_permissions_role_permission_target_unique ON %s (%s, %s, target_type, %s)",
			grants, r, p, t,
		))
	}

	return exec(ctx,
		fmt.Sprintf(
			"CREATE UNIQUE INDEX role_has_permissions_broad_unique ON %s (%s, %s) WHERE target_type IS NULL AND %s IS NULL",
			grants, r, p, t,
		),
		fmt.Sprintf(
			"CREATE UNIQUE INDEX role_has_permissions_target_unique ON %s (%s, %s, target_type, %s) WHERE target_type IS NOT NULL AND %s IS NOT NULL",
			grants, r, p, t, t,
		),
	)
}

func createModelHasRolesTable(ctx context.Context, s Schema) error {
	role, model := s.Columns.RolePivotKey, s.Columns.ModelMorphKey

	return schema.Create(ctx, s.Tables.ModelHasRoles, func(table *schema.Blueprint) {
		keyColumn(table, role, s.Keys.Primary)
		table.String("model_type")
		keyColumn(table, model, s.Keys.ModelMorph)

		// The model side is polymorphic, so it has no foreign key: when a model
		// that holds roles is deleted, removing its assignments is the
		// application's job.
		table.Foreign(role).References(s.Tables.Roles, "id").CascadeOnDelete()

		table.Index("model_type", model).Name("model_has_roles_model_index")
		table.Unique(role, "model_type", model).Name("model_has_roles_role_model_unique")
	})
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

// partialIndexes reports whether d supports partial indexes (CREATE INDEX …
// WHERE). MySQL and MariaDB don't.
func partialIndexes(d db.Dialect) bool {
	return d == db.Postgres || d == db.SQLite
}

func exec(ctx context.Context, statements ...string) error {
	for _, statement := range statements {
		if _, err := db.Exec(ctx, statement); err != nil {
			return err
		}
	}

	return nil
}
