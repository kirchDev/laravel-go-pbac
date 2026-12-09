package main

import (
	"context"
	"path/filepath"
	"slices"
	"testing"

	"go.laravel.com/db"
	"go.laravel.com/db/sqlite"
)

// described creates the table and its index on a SQLite database of its own
// and returns what the dump says about the table.
func described(t *testing.T, statements ...string) []string {
	t.Helper()
	conn, err := db.Open(db.Config{URL: "sqlite:" + filepath.Join(t.TempDir(), "parity.sqlite")}, sqlite.Driver)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = conn.Close() })
	ctx := conn.Context(context.Background())
	for _, statement := range statements {
		if _, err := db.Exec(ctx, statement); err != nil {
			t.Fatalf("%s: %v", statement, err)
		}
	}
	lines, err := sqliteTable(ctx, "roles")
	if err != nil {
		t.Fatal(err)
	}

	return lines
}

func TestTheSQLiteDumpTellsCollationsApart(t *testing.T) {
	const index = `CREATE UNIQUE INDEX roles_name_unique ON roles (name)`
	binary := described(t, `CREATE TABLE roles (id integer primary key, name varchar not null)`, index)

	for name, statements := range map[string][]string{
		"a column that ignores case":            {`CREATE TABLE roles (id integer primary key, name varchar not null collate nocase)`, index},
		"a column that ignores trailing spaces": {`CREATE TABLE roles (id integer primary key, name varchar not null collate rtrim)`, index},
		"an index that ignores case": {
			`CREATE TABLE roles (id integer primary key, name varchar not null)`,
			`CREATE UNIQUE INDEX roles_name_unique ON roles (name collate nocase)`,
		},
	} {
		if got := described(t, statements...); slices.Equal(got, binary) {
			t.Errorf("%s is dumped like one that compares byte for byte:\n%v", name, got)
		}
	}

	again := described(t, `CREATE TABLE "roles" ("id" integer primary key, "name" varchar not null collate binary)`, index)
	if !slices.Equal(again, binary) {
		t.Errorf("the same table written another way is dumped differently:\n got  %v\n want %v", again, binary)
	}
}
