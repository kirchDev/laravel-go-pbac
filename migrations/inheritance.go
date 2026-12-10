package migrations

import (
	"context"
	"fmt"
	"strings"

	"go.laravel.com/db"
	"go.laravel.com/schema"
)

// addRoleInheritance adds the column that limits an assignment to the holders
// of another role. An assignment without that limit stays unique per role and
// holder.
func addRoleInheritance(ctx context.Context, s Schema) error {
	assignments, roles := s.Tables.ModelHasRoles, s.Tables.Roles
	holder := []string{s.Columns.RolePivotKey, "model_type", s.Columns.ModelMorphKey}
	d := dialect(ctx)

	if mysqlFamily(d) {
		// The foreign key on the role column needs an index of its own before
		// the unique index it has used so far is dropped.
		if err := addIndexIfMissing(ctx, assignments, "model_has_roles_role_index", func(table *schema.Blueprint) {
			table.Index(s.Columns.RolePivotKey).Name("model_has_roles_role_index")
		}); err != nil {
			return err
		}
	}

	present, err := schema.HasColumn(ctx, assignments, "only_for_role_id")
	if err != nil {
		return err
	}
	switch {
	case present:
	case d == db.SQLite:
		// An inline reference adds the foreign key without rebuilding the
		// table.
		kind := "integer"
		if s.Keys.Primary == UUID || s.Keys.Primary == ULID {
			kind = "varchar"
		}
		err = exec(ctx, fmt.Sprintf(
			"ALTER TABLE %s ADD COLUMN only_for_role_id %s REFERENCES %s(id) ON DELETE CASCADE",
			d.Quote(assignments), kind, d.Quote(roles),
		))
	default:
		var parent *mysqlColumn
		if parent, err = parentKey(ctx, roles); err != nil {
			return err
		}
		if parent != nil && parent.Type == "uuid" {
			// The roles' key is of MariaDB's UUID type, which the schema
			// builder doesn't write.
			err = exec(ctx, fmt.Sprintf("ALTER TABLE %s ADD only_for_role_id UUID NULL", d.Quote(assignments)))

			break
		}
		err = schema.Alter(ctx, assignments, func(table *schema.Blueprint) {
			referencingKey(table, "only_for_role_id", s.Keys.Primary, parent).Nullable()
		})
	}
	if err != nil {
		return err
	}

	if d != db.SQLite {
		constrained, err := hasForeignKey(ctx, assignments, "only_for_role_id")
		if err != nil {
			return err
		}
		if !constrained {
			err := schema.Alter(ctx, assignments, func(table *schema.Blueprint) {
				table.Foreign("only_for_role_id").References(roles, "id").CascadeOnDelete()
			})
			if err != nil {
				return err
			}
		}
	}

	if err := addIndexIfMissing(ctx, assignments, "model_has_roles_restricted_unique", func(table *schema.Blueprint) {
		table.Unique(append(holder[:len(holder):len(holder)], "only_for_role_id")...).Name("model_has_roles_restricted_unique")
	}); err != nil {
		return err
	}
	if err := addUnrestrictedUnique(ctx, assignments, holder); err != nil {
		return err
	}

	return dropIndexIfPresent(ctx, assignments, assignmentUnique)
}

// addUnrestrictedUnique keeps an assignment without a limit unique per role
// and holder: its NULL never collides in the index that includes the limit.
func addUnrestrictedUnique(ctx context.Context, assignments string, holder []string) error {
	const name = "model_has_roles_unrestricted_unique"
	present, err := schema.HasIndex(ctx, assignments, name)
	if err != nil || present {
		return err
	}

	d := dialect(ctx)
	if !mysqlFamily(d) {
		quoted := make([]string, len(holder))
		for i, column := range holder {
			quoted[i] = d.Quote(column)
		}

		return exec(ctx, fmt.Sprintf(
			"CREATE UNIQUE INDEX %s ON %s (%s) WHERE only_for_role_id IS NULL",
			name, d.Quote(assignments), strings.Join(quoted, ", "),
		))
	}

	// A run that stopped after adding the generated column starts it over.
	generated, err := schema.HasColumn(ctx, assignments, "pbac_unrestricted")
	if err != nil {
		return err
	}
	if generated {
		if err := exec(ctx, fmt.Sprintf("ALTER TABLE %s DROP COLUMN pbac_unrestricted", d.Quote(assignments))); err != nil {
			return err
		}
	}
	// MariaDB pads a CHAR value to its full length under one of its SQL modes;
	// trimming keeps the expression independent of the mode.
	limit := "only_for_role_id"
	if d == db.MariaDB {
		limit = "RTRIM(only_for_role_id)"
	}

	if err := exec(ctx, fmt.Sprintf(
		"ALTER TABLE %s ADD pbac_unrestricted TINYINT(1) AS (CASE WHEN %s IS NULL THEN 1 ELSE NULL END)", d.Quote(assignments), limit,
	)); err != nil {
		return err
	}

	return schema.Alter(ctx, assignments, func(table *schema.Blueprint) {
		table.Unique(append(holder[:len(holder):len(holder)], "pbac_unrestricted")...).Name(name)
	})
}

func addIndexIfMissing(ctx context.Context, table, name string, define func(table *schema.Blueprint)) error {
	present, err := schema.HasIndex(ctx, table, name)
	if err != nil || present {
		return err
	}

	return schema.Alter(ctx, table, define)
}
