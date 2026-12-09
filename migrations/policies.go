package migrations

import (
	"context"

	"go.laravel.com/schema"
)

// createPolicies creates the policies and the permissions each one names.
// A policy belongs to a context or to none, as a role does.
func createPolicies(ctx context.Context, s Schema) error {
	permission := s.Columns.PermissionPivotKey
	policy := s.PolicyPivotKey()
	mysql := mysqlFamily(dialect(ctx))

	parent, err := parentKey(ctx, s.Tables.Permissions)
	if err != nil {
		return err
	}

	// The new keys take the type the permissions' ids have. On MariaDB that
	// is its UUID type only where the ids already are of it: a table from
	// before stores them as text, which a UUID column can't reference.
	kind := s.Keys.Primary
	if parent != nil && parent.Type != "uuid" {
		kind = ""
	}

	err = newTable{
		name:    s.Tables.Policies,
		columns: []string{"id", "name", "applies_to", "all_permissions", "enabled", "context_type", "context_id"},
		keys:    []key{{name: "id", kind: kind}},
		define: func(table *schema.Blueprint) {
			if s.Keys.Primary == UUID || s.Keys.Primary == ULID {
				referencingKey(table, "id", s.Keys.Primary, parent).Primary()
			} else {
				table.ID()
			}
			table.String("name")
			table.String("applies_to").Length(6)
			table.Boolean("all_permissions")
			table.Boolean("enabled").Default(true)
			if mysql {
				// Bytes keep both the case and the trailing spaces of a context
				// on MySQL and MariaDB.
				table.Binary("context_type").Length(1020).Nullable()
				table.Binary("context_id").Length(764).Nullable()
			} else {
				table.String("context_type").Nullable()
				table.String("context_id").Length(191).Nullable()
			}
		},
		indexes: []index{{name: "pbac_policy_context_index", define: func(table *schema.Blueprint) {
			table.Index("context_type", "context_id").Name("pbac_policy_context_index")
		}}},
	}.create(ctx)
	if err != nil {
		return err
	}

	return newTable{
		name:    s.Tables.PolicyHasPermissions,
		columns: []string{policy, permission},
		keys:    []key{{name: policy, kind: kind}, {name: permission, kind: kind}},
		define: func(table *schema.Blueprint) {
			referencingKey(table, policy, s.Keys.Primary, parent)
			referencingKey(table, permission, s.Keys.Primary, parent)
			table.Primary(policy, permission)
		},
		foreign: []foreignKey{{column: policy, parent: s.Tables.Policies}, {column: permission, parent: s.Tables.Permissions}},
	}.create(ctx)
}
