package migrations

import (
	"context"
	"fmt"
	"regexp"
	"slices"
	"strconv"
	"strings"

	"go.laravel.com/db"
	"go.laravel.com/schema"
)

var textColumn = regexp.MustCompile(`^(var)?char\((\d+)\)$`)

// identityChange is one column that has to compare byte for byte.
type identityChange struct {
	column mysqlColumn
	length int
}

// reference is a foreign key of the package: child.key references parent.id.
type reference struct {
	parent, child, key string
}

// preserveExactModelIdentities makes MySQL and MariaDB compare every identity
// the package stores byte for byte: keys, morph types and conditions that
// differ only in case, accents or trailing spaces are different identities.
// PostgreSQL and SQLite already compare them that way.
func preserveExactModelIdentities(ctx context.Context, s Schema) error {
	d := dialect(ctx)
	if !mysqlFamily(d) {
		return nil
	}
	collation := binaryCollation(d)
	bytes, err := binaryStorage(ctx)
	if err != nil {
		return err
	}

	roles, permissions := s.Tables.Roles, s.Tables.Permissions
	assignments, grants := s.Tables.ModelHasRoles, s.Tables.RoleHasPermissions
	role, permission := s.Columns.RolePivotKey, s.Columns.PermissionPivotKey
	tables := []string{roles, permissions, assignments, grants}
	identifiers := map[string][]string{
		roles:       {"id", "context_type", "context_id"},
		permissions: {"id"},
		assignments: {role, "model_type", s.Columns.ModelMorphKey, "only_for_role_id"},
		grants:      {role, permission, "target_type", s.Columns.TargetMorphKey, "condition"},
	}

	changes := map[string][]identityChange{}
	for _, table := range tables {
		columns, err := mysqlColumns(ctx, table)
		if err != nil {
			return err
		}
		for _, column := range columns {
			if !slices.Contains(identifiers[table], column.Name) || column.Collation == nil || *column.Collation == collation {
				continue
			}
			parts := textColumn.FindStringSubmatch(column.Type)
			if parts == nil {
				return refuse("pbac: convert the identity column %s.%s to %s before migrating: its type %s is not one this migration changes",
					table, column.Name, collation, column.Type)
			}
			length, _ := strconv.Atoi(parts[2])
			changes[table] = append(changes[table], identityChange{column: column, length: length})
		}
	}
	changed := func(table, column string) bool {
		return slices.ContainsFunc(changes[table], func(c identityChange) bool { return c.column.Name == column })
	}

	// A foreign key of the application on a changing id would stop the change
	// or be left pointing at a column of another collation.
	for _, parent := range []string{roles, permissions} {
		if !changed(parent, "id") {
			continue
		}
		type child struct {
			Table string `db:"child_table"`
			Key   string `db:"child_key"`
		}
		children, err := db.Select[child](ctx, `SELECT TABLE_NAME AS child_table, COLUMN_NAME AS child_key
			FROM information_schema.KEY_COLUMN_USAGE
			WHERE REFERENCED_TABLE_SCHEMA = DATABASE() AND REFERENCED_TABLE_NAME = ? AND REFERENCED_COLUMN_NAME = 'id'
				AND TABLE_SCHEMA = DATABASE()`, parent)
		if err != nil {
			return err
		}
		for _, c := range children {
			if (c.Table == assignments || c.Table == grants) && slices.Contains(identifiers[c.Table], c.Key) {
				continue
			}

			return refuse("pbac: the foreign key %s.%s references %s.id, whose collation changes to %s; change both together before migrating",
				c.Table, c.Key, parent, collation)
		}
	}

	references := []reference{
		{roles, assignments, role},
		{roles, assignments, "only_for_role_id"},
		{roles, grants, role},
		{permissions, grants, permission},
	}
	// Under the old collation a child could reference its parent in another
	// spelling of the same id; under the new one it has to be the same bytes.
	for _, r := range references {
		if !changed(r.parent, "id") {
			continue
		}
		key := d.Quote(r.key)
		if _, err := db.Exec(ctx, fmt.Sprintf(
			"UPDATE %s child JOIN %s parent ON child.%s = parent.id SET child.%s = parent.id WHERE BINARY child.%s <> BINARY parent.id",
			d.Quote(r.child), d.Quote(r.parent), key, key, key,
		)); err != nil {
			return err
		}
	}

	affected := func(r reference) bool { return changed(r.parent, "id") || changed(r.child, r.key) }
	// MariaDB refuses to change a column a foreign key uses, even with the
	// checks off, so its foreign keys step aside for the change.
	if d == db.MariaDB {
		for _, r := range references {
			if !affected(r) {
				continue
			}
			keys, err := schema.ForeignKeys(ctx, r.child)
			if err != nil {
				return err
			}
			for _, key := range keys {
				if !slices.Equal(key.Columns, []string{r.key}) {
					continue
				}
				if err := schema.Alter(ctx, r.child, func(table *schema.Blueprint) { table.DropForeign(key.Name) }); err != nil {
					return err
				}
			}
		}
	}

	// MySQL accepts a text foreign key only where both sides share a
	// collation, which no order of changes keeps true throughout, so the
	// checks are off while the columns change. The setting belongs to the
	// connection, which is the migration's own: a savepoint around the
	// changes would not survive the commit each of them implies.
	if err := exec(ctx, "SET foreign_key_checks = 0"); err != nil {
		return err
	}
	err = func() error {
		for _, table := range tables {
			for _, change := range changes[table] {
				if err := exec(ctx, change.statement(d, table, collation, bytes)); err != nil {
					return err
				}
			}
		}

		return nil
	}()
	if restored := exec(context.WithoutCancel(ctx), "SET foreign_key_checks = 1"); err == nil {
		err = restored
	}
	if err != nil || d != db.MariaDB {
		return err
	}

	for _, r := range references {
		constrained, err := hasForeignKey(ctx, r.child, r.key)
		if err != nil {
			return err
		}
		if constrained {
			continue
		}
		present, err := schema.HasColumn(ctx, r.child, r.key)
		if err != nil {
			return err
		}
		if !present {
			continue
		}
		if err := schema.Alter(ctx, r.child, func(table *schema.Blueprint) {
			table.Foreign(r.key).References(r.parent, "id").CascadeOnDelete()
		}); err != nil {
			return err
		}
	}

	return nil
}

// statement changes the column's collation, or stores it as bytes, and keeps
// everything else about it.
func (c identityChange) statement(d db.Dialect, table, collation string, bytes bool) string {
	var definition string
	switch {
	case bytes:
		definition = fmt.Sprintf("varbinary(%d)", c.length*4)
	case strings.HasPrefix(c.column.Type, "char"):
		definition = fmt.Sprintf("char(%d) CHARACTER SET utf8mb4 COLLATE %s", c.length, collation)
	default:
		definition = fmt.Sprintf("varchar(%d) CHARACTER SET utf8mb4 COLLATE %s", c.length, collation)
	}
	if c.column.Nullable == "YES" {
		definition += " NULL"
	} else {
		definition += " NOT NULL"
	}
	if value := c.defaultValue(d); value != "" {
		definition += " DEFAULT " + value
	}
	if c.column.Comment != "" {
		definition += " COMMENT " + quoteString(c.column.Comment)
	}

	return fmt.Sprintf("ALTER TABLE %s MODIFY %s %s", d.Quote(table), d.Quote(c.column.Name), definition)
}

// defaultValue returns the column's default as SQL, or "" when it has none.
func (c identityChange) defaultValue(d db.Dialect) string {
	if c.column.Default == nil {
		return ""
	}
	value := *c.column.Default
	if d == db.MariaDB {
		// MariaDB reports the default as SQL: a quoted literal, an expression
		// or the keyword NULL.
		return "(" + value + ")"
	}
	if strings.Contains(c.column.Extra, "DEFAULT_GENERATED") {
		// MySQL reports an expression without its parentheses and with one
		// layer of string escaping.
		return "(" + strings.NewReplacer(`\\`, `\`, `\'`, `'`, `\"`, `"`, `\0`, "\x00", `\n`, "\n", `\r`, "\r", `\Z`, "\x1a").Replace(value) + ")"
	}

	return quoteString(value)
}

// quoteString writes s as a string literal of MySQL and MariaDB.
func quoteString(s string) string {
	return "'" + strings.NewReplacer(`\`, `\\`, `'`, `''`).Replace(s) + "'"
}
