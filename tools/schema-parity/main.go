// Command schema-parity runs this module's migrations against a database, or
// prints a database's PBAC tables in a form that is the same whatever created
// them. run.sh drives it to compare the tables with the ones laravel-pbac
// creates for the same settings.
package main

import (
	"context"
	"fmt"
	"os"
	"regexp"
	"slices"
	"strings"

	"go.laravel.com/db"
	"go.laravel.com/db/mysql"
	"go.laravel.com/db/postgres"
	"go.laravel.com/db/sqlite"

	"github.com/kirchDev/laravel-go-pbac/migrations"
)

func main() {
	if len(os.Args) != 2 || !slices.Contains([]string{"migrate", "seed", "dump"}, os.Args[1]) {
		fmt.Fprintln(os.Stderr, "usage: DATABASE_URL=... schema-parity migrate|seed|dump")
		os.Exit(2)
	}

	conn, err := db.Open(db.Config{URL: os.Getenv("DATABASE_URL")}, sqlite.Driver, mysql.Driver, postgres.Driver)
	if err == nil {
		defer func() { _ = conn.Close() }()
		ctx := conn.Context(context.Background())
		switch os.Args[1] {
		case "migrate":
			_, err = db.Migrator{DB: conn, Migrations: migrations.For(settings())}.Migrate(ctx)
		case "seed":
			err = seed(ctx)
		default:
			err = dump(ctx)
		}
	}
	if err != nil {
		fmt.Fprintln(os.Stderr, err)
		os.Exit(1)
	}
}

// settings reads the schema from the environment: PBAC_KEYS is the type of
// every key, PBAC_ORGANISATION_MORPH the morph type of a former organisation.
func settings() migrations.Schema {
	s := migrations.DefaultSchema()
	if kind := migrations.KeyType(os.Getenv("PBAC_KEYS")); kind != "" {
		s.Keys = migrations.Keys{Primary: kind, ModelMorph: kind, TargetMorph: kind}
	}
	s.Upgrade.OrganisationMorphType = os.Getenv("PBAC_ORGANISATION_MORPH")

	return s
}

// seed fills the tables of laravel-pbac 0.7 with a global role, roles of two
// organisations where the table has organisations, a grant and assignments,
// so an upgrade has rows to keep.
func seed(ctx context.Context) error {
	keys := map[string][]any{
		"uuid": {"0190c3e2-7b3a-7cc0-8f00-000000000001", "0190c3e2-7b3a-7cc0-8f00-000000000002", "0190c3e2-7b3a-7cc0-8f00-000000000003"},
		"ulid": {"01J0000000000000000000000A", "01J0000000000000000000000B", "01J0000000000000000000000C"},
	}[os.Getenv("PBAC_KEYS")]
	if keys == nil {
		keys = []any{1, 2, 3}
	}

	organisations, err := db.From(ctx).Schema().HasColumn(ctx, "roles", "organisation_id")
	if err != nil {
		return err
	}
	roles := []db.Values{{"id": keys[0], "name": "support"}, {"id": keys[1], "name": "owner"}, {"id": keys[2], "name": "editor"}}
	if organisations {
		roles[0]["organisation_id"], roles[1]["organisation_id"], roles[2]["organisation_id"] = nil, keys[0], keys[1]
		roles[2]["name"] = "owner"
	}
	if err := db.Table("roles").Insert(ctx, roles...); err != nil {
		return err
	}
	if err := db.Table("permissions").Insert(ctx, db.Values{"id": keys[0], "name": "posts.update"}); err != nil {
		return err
	}
	if err := db.Table("role_has_permissions").Insert(ctx,
		db.Values{"role_id": keys[1], "permission_id": keys[0], "target_type": nil, "target_id": nil},
		db.Values{"role_id": keys[2], "permission_id": keys[0], "target_type": "post", "target_id": keys[2]},
	); err != nil {
		return err
	}

	return db.Table("model_has_roles").Insert(ctx,
		db.Values{"role_id": keys[0], "model_type": "user", "model_id": keys[0]},
		db.Values{"role_id": keys[1], "model_type": "user", "model_id": keys[0]},
		db.Values{"role_id": keys[2], "model_type": "user", "model_id": keys[1]},
	)
}

var tables = []string{
	"roles", "permissions", "role_has_permissions", "model_has_roles",
	"policies", "policy_has_permissions", "pbac_assignment_locks",
}

// dump prints one line per column, index, foreign key and check of every
// table, and the roles as they are stored.
func dump(ctx context.Context) error {
	var lines []string
	for _, table := range tables {
		var (
			described []string
			err       error
		)
		switch db.From(ctx).Dialect() {
		case db.SQLite:
			described, err = sqliteTable(ctx, table)
		case db.Postgres:
			described, err = postgresTable(ctx, table)
		default:
			described, err = mysqlTable(ctx, table)
		}
		if err != nil {
			return err
		}
		for _, line := range described {
			lines = append(lines, table+" "+line)
		}
	}

	roles, err := query(ctx, `SELECT 'row ' || CAST(id AS CHAR(64)) || ' name=' || name || ' context=' ||
		COALESCE(context_type, 'NULL') || ':' || COALESCE(context_id, 'NULL') FROM roles ORDER BY 1`)
	if db.From(ctx).Dialect() == db.MySQL || db.From(ctx).Dialect() == db.MariaDB {
		roles, err = query(ctx, `SELECT CONCAT('row ', id, ' name=', name, ' context=',
			COALESCE(context_type, 'NULL'), ':', COALESCE(context_id, 'NULL')) FROM roles ORDER BY 1`)
	}
	if err != nil {
		return err
	}
	for _, role := range roles {
		lines = append(lines, "roles "+role)
	}

	fmt.Println(strings.Join(lines, "\n"))

	return nil
}

func query(ctx context.Context, sql string, args ...any) ([]string, error) {
	return db.Select[string](ctx, sql, args...)
}

// sorted returns the lines of every query in one sorted list; columns come
// first and keep their order.
func sorted(ctx context.Context, columns string, rest []string, args ...any) ([]string, error) {
	lines, err := query(ctx, columns, args...)
	if err != nil {
		return nil, err
	}
	var others []string
	for _, sql := range rest {
		found, err := query(ctx, sql, args...)
		if err != nil {
			return nil, err
		}
		others = append(others, found...)
	}
	slices.Sort(others)

	return append(lines, others...), nil
}

func mysqlTable(ctx context.Context, table string) ([]string, error) {
	return sorted(ctx,
		`SELECT CONCAT('column ', COLUMN_NAME, ' ', COLUMN_TYPE, ' nullable=', IS_NULLABLE,
			' default=', COALESCE(COLUMN_DEFAULT, 'NULL'), ' collation=', COALESCE(COLLATION_NAME, 'NULL'),
			' extra=', EXTRA, ' generated=', COALESCE(GENERATION_EXPRESSION, ''))
		FROM information_schema.COLUMNS WHERE TABLE_SCHEMA = DATABASE() AND TABLE_NAME = ? ORDER BY ORDINAL_POSITION`,
		[]string{
			`SELECT CONCAT('index ', INDEX_NAME, ' unique=', 1 - NON_UNIQUE, ' (',
				GROUP_CONCAT(CONCAT(COLUMN_NAME, COALESCE(CONCAT('(', SUB_PART, ')'), '')) ORDER BY SEQ_IN_INDEX), ')')
			FROM information_schema.STATISTICS WHERE TABLE_SCHEMA = DATABASE() AND TABLE_NAME = ? GROUP BY INDEX_NAME, NON_UNIQUE`,
			`SELECT CONCAT('foreign key ', k.CONSTRAINT_NAME, ' (', k.COLUMN_NAME, ') -> ', k.REFERENCED_TABLE_NAME, '(',
				k.REFERENCED_COLUMN_NAME, ') on delete ', r.DELETE_RULE, ' on update ', r.UPDATE_RULE)
			FROM information_schema.KEY_COLUMN_USAGE k
			JOIN information_schema.REFERENTIAL_CONSTRAINTS r
				ON r.CONSTRAINT_SCHEMA = k.CONSTRAINT_SCHEMA AND r.CONSTRAINT_NAME = k.CONSTRAINT_NAME AND r.TABLE_NAME = k.TABLE_NAME
			WHERE k.TABLE_SCHEMA = DATABASE() AND k.TABLE_NAME = ? AND k.REFERENCED_TABLE_NAME IS NOT NULL`,
			`SELECT CONCAT('check ', c.CHECK_CLAUSE)
			FROM information_schema.TABLE_CONSTRAINTS t
			JOIN information_schema.CHECK_CONSTRAINTS c
				ON c.CONSTRAINT_SCHEMA = t.CONSTRAINT_SCHEMA AND c.CONSTRAINT_NAME = t.CONSTRAINT_NAME
			WHERE t.CONSTRAINT_TYPE = 'CHECK' AND t.TABLE_SCHEMA = DATABASE() AND t.TABLE_NAME = ?`,
		}, table)
}

func postgresTable(ctx context.Context, table string) ([]string, error) {
	return sorted(ctx,
		`SELECT 'column ' || a.attname || ' ' || format_type(a.atttypid, a.atttypmod) || ' nullable=' || (NOT a.attnotnull)::text ||
			' default=' || COALESCE(regexp_replace(pg_get_expr(d.adbin, d.adrelid), 'nextval\(.*\)', 'nextval'), 'NULL') ||
			' collation=' || COALESCE(c.collname, 'NULL') || ' identity=' || a.attidentity::text
		FROM pg_attribute a
		LEFT JOIN pg_attrdef d ON d.adrelid = a.attrelid AND d.adnum = a.attnum
		LEFT JOIN pg_collation c ON c.oid = a.attcollation AND c.collname <> 'default'
		WHERE a.attrelid = to_regclass($1) AND a.attnum > 0 AND NOT a.attisdropped ORDER BY a.attnum`,
		[]string{
			`SELECT 'index ' || indexdef FROM pg_indexes WHERE schemaname = current_schema() AND tablename = $1`,
			`SELECT 'constraint ' || conname || ' ' || pg_get_constraintdef(oid) FROM pg_constraint WHERE conrelid = to_regclass($1)`,
		}, table)
}

var (
	spaces     = regexp.MustCompile(`\s+`)
	checks     = regexp.MustCompile(`(?i)check\s*\(`)
	whereOfSQL = regexp.MustCompile(`(?i)\swhere\s(.*)$`)
)

// sqliteTable reads what SQLite's pragmas say, and takes the checks and the
// conditions of partial indexes from the stored statements, without their
// quotes and spacing, which differ with what wrote them.
func sqliteTable(ctx context.Context, table string) ([]string, error) {
	type column struct {
		Name string `db:"name"`
		Line string `db:"line"`
	}
	columns, err := db.Select[column](ctx,
		`SELECT name, 'column ' || name || ' ' || lower(type) || ' notnull=' || "notnull" || ' default=' || COALESCE(dflt_value, 'NULL') ||
			' pk=' || pk || ' hidden=' || hidden AS line FROM pragma_table_xinfo(?) ORDER BY cid`, table)
	if err != nil {
		return nil, err
	}
	var lines []string
	for _, c := range columns {
		collation, err := sqliteCollation(ctx, table, c.Name)
		if err != nil {
			return nil, err
		}
		lines = append(lines, c.Line+" collation="+collation)
	}
	keys, err := query(ctx,
		`SELECT 'foreign key (' || "from" || ') -> ' || "table" || '(' || "to" || ') on delete ' || on_delete || ' on update ' || on_update
		FROM pragma_foreign_key_list(?)`, table)
	if err != nil {
		return nil, err
	}
	slices.Sort(keys)
	lines = append(lines, keys...)

	type index struct {
		Name    string  `db:"name"`
		Unique  int     `db:"unique"`
		Origin  string  `db:"origin"`
		Columns string  `db:"columns"`
		SQL     *string `db:"sql"`
	}
	indexes, err := db.Select[index](ctx, `SELECT l.name, l."unique", l.origin,
			(SELECT group_concat(COALESCE(name, '(expression)') || ' collation=' || lower(coll))
				FROM (SELECT name, coll FROM pragma_index_xinfo(l.name) WHERE key = 1 ORDER BY seqno)) AS columns,
			(SELECT sql FROM sqlite_master WHERE type = 'index' AND name = l.name) AS sql
		FROM pragma_index_list(?) l ORDER BY l.name`, table)
	if err != nil {
		return nil, err
	}
	for _, i := range indexes {
		name, where := i.Name, ""
		if i.Origin != "c" {
			// SQLite names the index of a primary key or of an inline unique
			// constraint itself.
			name = "(automatic " + i.Origin + ")"
		}
		if i.SQL != nil {
			if match := whereOfSQL.FindStringSubmatch(*i.SQL); match != nil {
				where = " where " + plain(match[1])
			}
		}
		lines = append(lines, fmt.Sprintf("index %s unique=%d (%s)%s", name, i.Unique, i.Columns, where))
	}

	statement, err := db.SelectOne[string](ctx, "SELECT sql FROM sqlite_master WHERE type = 'table' AND name = ?", table)
	if err != nil {
		return nil, err
	}
	var found []string
	for _, at := range checks.FindAllStringIndex(statement, -1) {
		depth, end := 1, at[1]
		for end < len(statement) && depth > 0 {
			switch statement[end] {
			case '(':
				depth++
			case ')':
				depth--
			}
			end++
		}
		found = append(found, "check "+plain(statement[at[1]:end-1]))
	}
	slices.Sort(found)

	return append(lines, found...), nil
}

// sqliteCollation names the collation a column compares text with: binary,
// nocase or rtrim. No pragma says it, so two comparisons under the column's
// own rules tell them apart: a compound query compares a column by the
// collation its first part gives it, also when that part returns no row.
func sqliteCollation(ctx context.Context, table, column string) (string, error) {
	quote := db.From(ctx).Dialect().Quote
	same := func(a, b string) (bool, error) {
		equal, err := db.SelectOne[int](ctx, fmt.Sprintf(
			`SELECT x.c = y.c FROM (SELECT %s AS c FROM %s WHERE 0 UNION ALL SELECT ?) x, (SELECT ? AS c) y`,
			quote(column), quote(table),
		), a, b)

		return equal == 1, err
	}

	if ignoresCase, err := same("a", "A"); err != nil || ignoresCase {
		return "nocase", err
	}
	if ignoresSpaces, err := same("a", "a "); err != nil || ignoresSpaces {
		return "rtrim", err
	}

	return "binary", nil
}

func plain(sql string) string {
	return strings.ToLower(spaces.ReplaceAllString(strings.NewReplacer(`"`, "", "`", "").Replace(strings.TrimSpace(sql)), " "))
}
