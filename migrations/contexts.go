package migrations

import (
	"context"
	"fmt"
	"slices"
	"strings"

	"go.laravel.com/db"
	"go.laravel.com/schema"
)

const (
	organisationIndex = "roles_organisation_foreign_key_index"
	globalNameIndex   = "roles_global_name_unique"
	contextNameIndex  = "roles_name_context_unique"
	assignmentUnique  = "model_has_roles_role_model_unique"
)

// scopeRoleAssignmentsToContexts gives every role a context, or none for a
// global role, and turns the roles of a former organisation into roles of
// that organisation's model. A role keeps its id, so its permissions and its
// assignments stay with it.
//
// Every refusal is checked before the first change. MySQL and MariaDB commit
// each schema statement on its own, so every step first looks at what is
// already there and an interrupted run can be run again.
func scopeRoleAssignmentsToContexts(ctx context.Context, s Schema) error {
	roles, assignments := s.Tables.Roles, s.Tables.ModelHasRoles
	d := dialect(ctx)

	legacy, err := legacyOrganisationColumn(ctx, s)
	if err != nil {
		return err
	}
	convert := false
	if legacy != "" {
		if d == db.SQLite {
			tooOld, err := older(ctx, 3, 35)
			if err != nil {
				return err
			}
			if tooOld {
				return refuse("pbac: upgrade SQLite to 3.35 or later before migrating: the organisation column %s on %s has to be removed", legacy, roles)
			}
		}
		convert, err = db.Table(roles).WhereNotNull(legacy).Exists(ctx)
		if err != nil {
			return err
		}
		if convert && s.Upgrade.OrganisationMorphType == "" {
			return refuse(
				"pbac: %s holds roles of an organisation, which become roles of that organisation's model; set Schema.Upgrade.OrganisationMorphType to its morph type before migrating",
				roles,
			)
		}
	}

	conflicts, err := conflictingGlobalNames(ctx, roles, legacy)
	if err != nil {
		return err
	}
	if len(conflicts) > 0 {
		return refuse("pbac: global roles share a name, rename or merge them before migrating: %s", strings.Join(conflicts, ", "))
	}

	// A development version of this migration added context columns to the
	// assignments. Only their empty form can be dropped: a filled one holds
	// assignments this migration cannot interpret.
	leftover, err := leftoverAssignmentContexts(ctx, assignments)
	if err != nil {
		return err
	}
	if len(leftover) > 0 {
		filled := make([]string, len(leftover))
		for i, column := range leftover {
			filled[i] = column + " IS NOT NULL"
		}
		found, err := db.Table(assignments).WhereRaw(strings.Join(filled, " OR ")).Exists(ctx)
		if err != nil {
			return err
		}
		if found {
			return refuse("pbac: %s holds context columns with values from a development version; restore the backup taken before that version and migrate from there", assignments)
		}
		if d == db.SQLite {
			tooOld, err := older(ctx, 3, 35)
			if err != nil {
				return err
			}
			if tooOld {
				return refuse("pbac: upgrade SQLite to 3.35 or later before migrating: the context columns a development version left on %s have to be removed", assignments)
			}
		}
	}

	if legacy != "" {
		if legacy, err = relocateLegacyColumn(ctx, roles, legacy); err != nil {
			return err
		}
	}
	if err := addRoleContext(ctx, roles); err != nil {
		return err
	}
	if convert {
		_, err := db.Exec(ctx, fmt.Sprintf(
			"UPDATE %s SET context_type = ?, context_id = %s WHERE %s IS NOT NULL",
			d.Quote(roles), d.Quote(legacy), d.Quote(legacy),
		), s.Upgrade.OrganisationMorphType)
		if err != nil {
			return err
		}
	}
	if err := finishRoleScope(ctx, roles, legacy); err != nil {
		return err
	}
	if err := installGlobalNameIndex(ctx, roles); err != nil {
		return err
	}
	if err := dropIndexIfPresent(ctx, roles, "roles_name_unique"); err != nil {
		return err
	}

	for _, column := range leftover {
		if err := exec(ctx, fmt.Sprintf("ALTER TABLE %s DROP COLUMN %s", d.Quote(assignments), column)); err != nil {
			return err
		}
	}
	unique, err := schema.HasIndex(ctx, assignments, assignmentUnique)
	if err != nil || unique {
		return err
	}

	return schema.Alter(ctx, assignments, func(table *schema.Blueprint) {
		table.Unique(s.Columns.RolePivotKey, "model_type", s.Columns.ModelMorphKey).Name(assignmentUnique)
	})
}

// legacyOrganisationColumn returns the column on the roles table that held a
// role's organisation, under the name it is stored by now, or "" when there
// is none.
//
// The column is recognised by the index it was created with, which follows it
// through a rename. A column the application named context_type or context_id
// is moved aside first and keeps an index that says which one it was.
func legacyOrganisationColumn(ctx context.Context, s Schema) (string, error) {
	roles, d := s.Tables.Roles, dialect(ctx)

	original, err := indexedColumn(ctx, roles, organisationIndex)
	if err != nil {
		return "", err
	}
	stored := original
	for _, name := range []string{"context_type", "context_id"} {
		relocated, err := indexedColumn(ctx, roles, "roles_legacy_"+name+"_index")
		if err != nil {
			return "", err
		}
		if relocated != "" {
			original, stored = name, relocated

			break
		}
	}

	candidates := []string{original}
	if original == "" {
		if candidates, err = unindexedLegacyColumns(ctx, roles); err != nil {
			return "", err
		}
	}
	for _, candidate := range candidates {
		if sameColumn(d, candidate, s.Upgrade.OrganisationColumn) {
			if stored != "" {
				return stored, nil
			}

			return candidate, nil
		}
	}
	if len(candidates) > 0 {
		return "", refuse(
			"pbac: %s still has a column from before contexts (%s), and Schema.Upgrade.OrganisationColumn names %q; set it to the former organisation column before migrating",
			roles, strings.Join(candidates, ", "), s.Upgrade.OrganisationColumn,
		)
	}

	return "", nil
}

// unindexedLegacyColumns lists the columns that may have held a role's
// organisation when no index says which one did: an interrupted earlier run
// can have dropped every index of the old roles table.
func unindexedLegacyColumns(ctx context.Context, roles string) ([]string, error) {
	indexes, err := schema.Indexes(ctx, roles)
	if err != nil {
		return nil, err
	}
	for _, index := range indexes {
		if !index.Unique {
			continue
		}
		if index.Name == "roles_name_unique" && slices.Equal(index.Columns, []string{"name"}) ||
			index.Name == contextNameIndex && slices.Equal(index.Columns, []string{"name", "context_type", "context_id"}) {
			return nil, nil
		}
	}

	names, err := columnNames(ctx, roles)
	if err != nil {
		return nil, err
	}
	d := dialect(ctx)
	var candidates []string
	beforeName := true
	for _, column := range names {
		if column == "name" {
			beforeName = false
		}
		if slices.Contains([]string{"id", "name", "created_at", "updated_at"}, column) {
			continue
		}
		// The organisation column came before the name, where neither a context
		// column nor the generated one of this migration is ever added.
		own := sameColumn(d, column, "context_type") || sameColumn(d, column, "context_id") || sameColumn(d, column, "pbac_global")
		if beforeName || !own {
			candidates = append(candidates, column)
		}
	}

	return candidates, nil
}

// conflictingGlobalNames lists the names more than one global role carries.
// The old index on organisation and name let them through wherever NULLs
// never collide.
func conflictingGlobalNames(ctx context.Context, roles, legacy string) ([]string, error) {
	d := dialect(ctx)
	var global []string
	if legacy != "" {
		global = append(global, d.Quote(legacy)+" IS NULL")
	}
	context, err := columnNamed(ctx, roles, "context_type")
	if err != nil {
		return nil, err
	}
	if context != "" {
		global = append(global, d.Quote(context)+" IS NULL")
	}
	where := ""
	if len(global) > 0 {
		where = " WHERE " + strings.Join(global, " AND ")
	}

	return db.Select[string](ctx, fmt.Sprintf(
		"SELECT name FROM %s%s GROUP BY name HAVING COUNT(*) > 1 ORDER BY name", d.Quote(roles), where,
	))
}

// leftoverAssignmentContexts lists the context columns the assignments still
// have. A run that stopped between dropping the two has left one of them.
func leftoverAssignmentContexts(ctx context.Context, assignments string) ([]string, error) {
	unique, err := schema.HasIndex(ctx, assignments, assignmentUnique)
	if err != nil || unique {
		return nil, err
	}

	var leftover []string
	for _, column := range []string{"context_type", "context_id"} {
		present, err := schema.HasColumn(ctx, assignments, column)
		if err != nil {
			return nil, err
		}
		if present {
			leftover = append(leftover, column)
		}
	}

	return leftover, nil
}

// relocateLegacyColumn makes room for the context columns where the
// organisation column carries one of their names, and returns the name the
// column is stored under afterwards.
func relocateLegacyColumn(ctx context.Context, roles, legacy string) (string, error) {
	d := dialect(ctx)
	reserved := ""
	for _, name := range []string{"context_type", "context_id"} {
		if sameColumn(d, legacy, name) {
			reserved = name

			break
		}
	}

	if reserved == "" {
		// An interrupted earlier run can have dropped the index the column is
		// recognised by; the next run needs it again.
		for _, name := range []string{organisationIndex, "roles_legacy_context_type_index", "roles_legacy_context_id_index"} {
			column, err := indexedColumn(ctx, roles, name)
			if err != nil || column != "" {
				return legacy, err
			}
		}

		return legacy, schema.Alter(ctx, roles, func(table *schema.Blueprint) {
			table.Index(legacy).Name(organisationIndex)
		})
	}

	// The index is created before the rename and follows it, so a run that
	// stops between the two still finds the column.
	index := "roles_legacy_" + reserved + "_index"
	column, err := indexedColumn(ctx, roles, index)
	if err != nil {
		return "", err
	}
	if column == "" {
		if err := schema.Alter(ctx, roles, func(table *schema.Blueprint) { table.Index(legacy).Name(index) }); err != nil {
			return "", err
		}
	}

	temporary := "pbac_legacy_" + reserved
	for suffix := 1; ; suffix++ {
		taken, err := columnNamed(ctx, roles, temporary)
		if err != nil {
			return "", err
		}
		if taken == "" {
			break
		}
		temporary = fmt.Sprintf("pbac_legacy_%s_%d", reserved, suffix)
	}

	return temporary, schema.Alter(ctx, roles, func(table *schema.Blueprint) { table.RenameColumn(legacy, temporary) })
}

// addRoleContext adds the two context columns. A context's key is stored as
// text, whatever the key type of its model, and both columns compare byte for
// byte: two contexts that differ in case or in a trailing space are two
// contexts.
func addRoleContext(ctx context.Context, roles string) error {
	d := dialect(ctx)
	table := d.Quote(roles)
	morphType, contextID := "VARCHAR(255)", "VARCHAR(191)"
	if d == db.SQLite {
		morphType = "VARCHAR"
	}
	if mysqlFamily(d) {
		bytes, err := binaryStorage(ctx)
		if err != nil {
			return err
		}
		if bytes {
			morphType, contextID = "VARBINARY(1020)", "VARBINARY(764)"
		} else {
			morphType += " COLLATE " + binaryCollation(d)
			contextID += " COLLATE " + binaryCollation(d)
		}
	}

	column, err := columnNamed(ctx, roles, "context_type")
	if err != nil {
		return err
	}
	if column == "" {
		if err := exec(ctx, fmt.Sprintf("ALTER TABLE %s ADD COLUMN context_type %s NULL", table, morphType)); err != nil {
			return err
		}
	}
	if column, err = columnNamed(ctx, roles, "context_id"); err != nil || column != "" {
		return err
	}

	// A context is whole or absent. SQLite takes the check with the column;
	// the others take it as a constraint of the table.
	check := "CHECK ((context_type IS NULL) = (context_id IS NULL))"
	if d != db.SQLite {
		check = ", ADD " + check
	} else {
		check = " " + check
	}

	return exec(ctx, fmt.Sprintf("ALTER TABLE %s ADD COLUMN context_id %s NULL%s", table, contextID, check))
}

// finishRoleScope makes a role's name unique within its context and removes
// the organisation column with its indexes.
func finishRoleScope(ctx context.Context, roles, legacy string) error {
	unique, err := schema.HasIndex(ctx, roles, contextNameIndex)
	if err != nil {
		return err
	}
	if !unique {
		// Created before the old index goes, so the names stay unique at every
		// point a run can stop at.
		err := schema.Alter(ctx, roles, func(table *schema.Blueprint) {
			table.Unique("name", "context_type", "context_id").Name(contextNameIndex)
		})
		if err != nil {
			return err
		}
	}
	if legacy == "" {
		return nil
	}

	d := dialect(ctx)
	indexes, err := schema.Indexes(ctx, roles)
	if err != nil {
		return err
	}
	for _, index := range indexes {
		// MySQL and MariaDB drop an index on the column alone together with
		// the column, which keeps the column recognisable until then.
		if mysqlFamily(d) && slices.Equal(index.Columns, []string{legacy}) {
			continue
		}
		if slices.Contains(index.Columns, legacy) || index.Name == globalNameIndex {
			if err := dropIndex(ctx, roles, index.Name); err != nil {
				return err
			}
		}
	}

	return exec(ctx, fmt.Sprintf("ALTER TABLE %s DROP COLUMN %s", d.Quote(roles), d.Quote(legacy)))
}

// installGlobalNameIndex makes a name unique among the global roles, whose
// NULL context never collides in the index on name and context.
func installGlobalNameIndex(ctx context.Context, roles string) error {
	present, err := schema.HasIndex(ctx, roles, globalNameIndex)
	if err != nil || present {
		return err
	}

	d := dialect(ctx)
	if !mysqlFamily(d) {
		return exec(ctx, fmt.Sprintf("CREATE UNIQUE INDEX %s ON %s (name) WHERE context_type IS NULL", globalNameIndex, d.Quote(roles)))
	}

	// MySQL and MariaDB have no partial indexes. A generated column that is
	// NULL for a role with a context keeps those roles apart in the index.
	generated, err := columnNamed(ctx, roles, "pbac_global")
	if err != nil {
		return err
	}
	if generated == "" {
		// Written out, because MariaDB takes no NULL after a generated column.
		if err := exec(ctx, fmt.Sprintf(
			"ALTER TABLE %s ADD pbac_global TINYINT(1) AS (CASE WHEN context_type IS NULL THEN 1 ELSE NULL END)", d.Quote(roles),
		)); err != nil {
			return err
		}
	}

	return schema.Alter(ctx, roles, func(table *schema.Blueprint) {
		table.Unique("name", "pbac_global").Name(globalNameIndex)
	})
}

func dropIndexIfPresent(ctx context.Context, table, name string) error {
	present, err := schema.HasIndex(ctx, table, name)
	if err != nil || !present {
		return err
	}

	return dropIndex(ctx, table, name)
}
