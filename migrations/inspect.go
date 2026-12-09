package migrations

import (
	"context"
	"fmt"
	"slices"
	"strconv"
	"strings"

	"go.laravel.com/db"
	"go.laravel.com/schema"
)

func exec(ctx context.Context, statements ...string) error {
	for _, statement := range statements {
		if _, err := db.Exec(ctx, statement); err != nil {
			return err
		}
	}

	return nil
}

func dialect(ctx context.Context) db.Dialect {
	return db.From(ctx).Dialect()
}

// mysqlFamily reports whether d is MySQL or MariaDB, which have no partial
// indexes and commit every schema statement on its own.
func mysqlFamily(d db.Dialect) bool {
	return d == db.MySQL || d == db.MariaDB
}

// sameColumn reports whether a stored column name is the one asked for.
// PostgreSQL keeps the case of a quoted name; the others ignore it.
func sameColumn(d db.Dialect, stored, requested string) bool {
	return stored == requested || d != db.Postgres && strings.EqualFold(stored, requested)
}

// columnNames lists table's columns in table order.
func columnNames(ctx context.Context, table string) ([]string, error) {
	columns, err := schema.Columns(ctx, table)
	if err != nil {
		return nil, err
	}
	names := make([]string, len(columns))
	for i, column := range columns {
		names[i] = column.Name
	}

	return names, nil
}

// columnNamed returns the name table stores requested under, or "" when it
// has no such column.
func columnNamed(ctx context.Context, table, requested string) (string, error) {
	names, err := columnNames(ctx, table)
	if err != nil {
		return "", err
	}
	d := dialect(ctx)
	for _, stored := range names {
		if sameColumn(d, stored, requested) {
			return stored, nil
		}
	}

	return "", nil
}

// indexedColumn returns the first column of table's index name, or "" when
// there is no such index.
func indexedColumn(ctx context.Context, table, name string) (string, error) {
	indexes, err := schema.Indexes(ctx, table)
	if err != nil {
		return "", err
	}
	for _, index := range indexes {
		if index.Name == name && len(index.Columns) > 0 {
			return index.Columns[0], nil
		}
	}

	return "", nil
}

// dropIndex drops table's index. PostgreSQL holds a unique index the schema
// builder made as a constraint, and one made by CREATE UNIQUE INDEX as an
// index; each is dropped its own way.
func dropIndex(ctx context.Context, table string, name string) error {
	d := dialect(ctx)
	if mysqlFamily(d) {
		return exec(ctx, fmt.Sprintf("ALTER TABLE %s DROP INDEX %s", d.Quote(table), d.Quote(name)))
	}
	if d == db.Postgres {
		constraint, err := db.SelectOne[int](ctx,
			"SELECT COUNT(*) FROM pg_constraint WHERE conname = ? AND conrelid = to_regclass(?)", name, d.Quote(table))
		if err != nil {
			return err
		}
		if constraint > 0 {
			return exec(ctx, fmt.Sprintf("ALTER TABLE %s DROP CONSTRAINT %s", d.Quote(table), d.Quote(name)))
		}
	}

	return exec(ctx, "DROP INDEX "+d.Quote(name))
}

// serverVersion returns the database server's version as numbers, such as
// 8, 0, 17. MariaDB reports its own version.
func serverVersion(ctx context.Context) ([]int, error) {
	query := "SELECT VERSION()"
	if dialect(ctx) == db.SQLite {
		query = "SELECT sqlite_version()"
	}
	text, err := db.SelectOne[string](ctx, query)
	if err != nil {
		return nil, err
	}

	var version []int
	for part := range strings.SplitSeq(text, ".") {
		digits := 0
		for digits < len(part) && part[digits] >= '0' && part[digits] <= '9' {
			digits++
		}
		number, err := strconv.Atoi(part[:digits])
		if err != nil {
			break
		}
		version = append(version, number)
		if digits < len(part) {
			break
		}
	}

	return version, nil
}

// older reports whether the server's version is below want.
func older(ctx context.Context, want ...int) (bool, error) {
	version, err := serverVersion(ctx)

	return slices.Compare(version, want) < 0, err
}

// binaryCollation is the collation under which MySQL and MariaDB compare
// text byte for byte, trailing spaces included.
func binaryCollation(d db.Dialect) string {
	if d == db.MariaDB {
		return "utf8mb4_nopad_bin"
	}

	return "utf8mb4_0900_bin"
}

// binaryStorage reports whether the server is a MySQL too old to have a
// collation that keeps trailing spaces, so identities are stored as bytes.
func binaryStorage(ctx context.Context) (bool, error) {
	if dialect(ctx) != db.MySQL {
		return false, nil
	}

	return older(ctx, 8, 0, 17)
}

// key is a column that holds a key.
type key struct {
	name     string
	kind     KeyType
	nullable bool
}

// nativeUUIDs reports whether the server stores a UUID key in a type of its
// own, which MariaDB does from 10.7 on.
func nativeUUIDs(ctx context.Context) (bool, error) {
	if dialect(ctx) != db.MariaDB {
		return false, nil
	}
	tooOld, err := older(ctx, 10, 7)

	return !tooOld, err
}

// createTable creates table with its columns and indexes, and then its
// foreign keys.
//
// MariaDB stores a UUID key in its UUID type, which the schema builder
// doesn't write. The columns it created as text are changed before a foreign
// key holds them in place.
func createTable(ctx context.Context, table string, keys []key, define, constrain func(table *schema.Blueprint)) error {
	if constrain == nil {
		constrain = func(*schema.Blueprint) {}
	}
	native, err := nativeUUIDs(ctx)
	if err != nil {
		return err
	}
	var uuids []key
	for _, k := range keys {
		if native && k.kind == UUID {
			uuids = append(uuids, k)
		}
	}
	if len(uuids) == 0 {
		return schema.Create(ctx, table, func(table *schema.Blueprint) {
			define(table)
			constrain(table)
		})
	}

	if err := schema.Create(ctx, table, define); err != nil {
		return err
	}
	d := dialect(ctx)
	for _, k := range uuids {
		null := "NOT NULL"
		if k.nullable {
			null = "NULL"
		}
		if err := exec(ctx, fmt.Sprintf("ALTER TABLE %s MODIFY %s UUID %s", d.Quote(table), d.Quote(k.name), null)); err != nil {
			return err
		}
	}

	return schema.Alter(ctx, table, constrain)
}

// mysqlColumn is a column as MySQL's and MariaDB's information schema
// describes it.
type mysqlColumn struct {
	Name      string  `db:"name"`
	Type      string  `db:"type"`
	Collation *string `db:"collation"`
	Nullable  string  `db:"nullable"`
	Default   *string `db:"default_value"`
	Comment   string  `db:"comment"`
	Extra     string  `db:"extra"`
}

func mysqlColumns(ctx context.Context, table string) ([]mysqlColumn, error) {
	return db.Select[mysqlColumn](ctx, `SELECT COLUMN_NAME AS name, COLUMN_TYPE AS type, COLLATION_NAME AS collation,
		IS_NULLABLE AS nullable, COLUMN_DEFAULT AS default_value, COLUMN_COMMENT AS comment, EXTRA AS extra
		FROM information_schema.COLUMNS WHERE TABLE_SCHEMA = DATABASE() AND TABLE_NAME = ? ORDER BY ORDINAL_POSITION`, table)
}

func mysqlColumnNamed(ctx context.Context, table, name string) (*mysqlColumn, error) {
	columns, err := mysqlColumns(ctx, table)
	if err != nil {
		return nil, err
	}
	for i := range columns {
		if columns[i].Name == name {
			return &columns[i], nil
		}
	}

	return nil, fmt.Errorf("pbac: the table %s has no column %s", table, name)
}

// referencingKey adds a column that can reference the id column parent
// describes. MySQL and MariaDB accept a text foreign key only where both
// sides share a collation, and an id stored as bytes only from a column of
// the same bytes. parent is nil on the other databases.
func referencingKey(table *schema.Blueprint, name string, kind KeyType, parent *mysqlColumn) *db.Column {
	if kind == ID || kind == "" || parent == nil {
		return keyColumn(table, name, kind)
	}
	if parent.Collation != nil {
		charset, _, _ := strings.Cut(*parent.Collation, "_")

		return keyColumn(table, name, kind).Charset(charset).Collation(*parent.Collation)
	}
	if length, ok := strings.CutPrefix(parent.Type, "varbinary("); ok {
		if bytes, err := strconv.Atoi(strings.TrimSuffix(length, ")")); err == nil {
			return table.Binary(name).Length(bytes)
		}
	}

	return keyColumn(table, name, kind)
}

// parentKey describes the id column of table on MySQL and MariaDB, and is nil
// on the other databases.
func parentKey(ctx context.Context, table string) (*mysqlColumn, error) {
	if !mysqlFamily(dialect(ctx)) {
		return nil, nil
	}

	return mysqlColumnNamed(ctx, table, "id")
}

// hasForeignKey reports whether table has a foreign key on exactly column.
func hasForeignKey(ctx context.Context, table, column string) (bool, error) {
	keys, err := schema.ForeignKeys(ctx, table)
	if err != nil {
		return false, err
	}

	return slices.ContainsFunc(keys, func(key db.ForeignKeyInfo) bool {
		return slices.Equal(key.Columns, []string{column})
	}), nil
}
