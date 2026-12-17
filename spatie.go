package pbac

import (
	"context"
	"database/sql/driver"
	"errors"
	"flag"
	"fmt"
	"maps"
	"net/http"
	"regexp"
	"slices"
	"strconv"
	"strings"

	"go.laravel.com/console"
	"go.laravel.com/db"
	"go.laravel.com/schema"
)

// SpatieTables are the tables of a spatie/laravel-permission installation.
type SpatieTables struct {
	Roles              string
	Permissions        string
	RoleHasPermissions string
	ModelHasRoles      string
	// ModelHasPermissions holds the permissions given to models directly. An
	// empty name skips them.
	ModelHasPermissions string
}

// SpatieOptions drive one run of [MigrateFromSpatie]. The PBAC tables and
// columns it writes come from the installed package's [Config].
type SpatieOptions struct {
	// Source names the tables to read; [DefaultSpatieOptions] has spatie's
	// defaults.
	Source SpatieTables
	// TeamColumn is spatie's team column on roles and the model tables.
	TeamColumn string
	// Guard limits the run to rows whose guard_name is Guard. Empty migrates
	// every guard.
	Guard string
	// GuardPrefix prefixes role and permission names with "<guard>:", which
	// keeps several guards apart in PBAC's schema, which has none.
	GuardPrefix bool
	// MergeGuards allows flat imports to combine roles from different
	// guards when their names compare equal in the destination.
	MergeGuards bool
	// WithTeams keeps spatie's teams apart: a role of a team becomes a role
	// of that team as a context. Without it, a run that selects a role, an
	// assignment or a direct permission of a team stops before it writes.
	WithTeams bool
	// TeamType is the morph type of the team model, which the roles of a team
	// get as their context type. WithTeams requires it.
	TeamType string
	// CollapseDirectPermissions turns each model's direct permissions into a
	// role of its own, assigned to that model: user:<model key> among the
	// global roles, or user:<model key>:team:<team key> in a team.
	CollapseDirectPermissions bool
	// Commit keeps the result. Without it, the run happens in a transaction
	// that is rolled back, so it only counts the rows.
	Commit bool
}

// DefaultSpatieOptions returns spatie's default table and team column names,
// as a dry run.
func DefaultSpatieOptions() SpatieOptions {
	return SpatieOptions{
		Source: SpatieTables{
			Roles:               "roles",
			Permissions:         "permissions",
			RoleHasPermissions:  "role_has_permissions",
			ModelHasRoles:       "model_has_roles",
			ModelHasPermissions: "model_has_permissions",
		},
		TeamColumn: "team_id",
	}
}

// SpatieResult counts the rows each step of [MigrateFromSpatie] processed.
type SpatieResult struct {
	Permissions       int
	Roles             int
	RolePermissions   int
	RoleAssignments   int
	DirectPermissions int
	// Committed reports whether the rows were kept.
	Committed bool
}

// SpatieError is a run of [MigrateFromSpatie] that couldn't start, that found
// a conflict before writing anything, or that failed and left the PBAC
// tables as they were.
type SpatieError struct {
	Reason string
	Err    error
}

func (e *SpatieError) Error() string { return e.Reason }
func (e *SpatieError) Unwrap() error { return e.Err }

// StatusCode is 500: the migration is an operator's task, and a run that
// can't start or fails is a fault in the setup, not in a request.
func (*SpatieError) StatusCode() int { return http.StatusInternalServerError }

// errDryRun rolls a dry run's transaction back.
var errDryRun = errors.New("pbac: dry run")

// MigrateFromSpatie copies a spatie/laravel-permission installation's roles,
// permissions, grants and role assignments into the PBAC tables, which
// therefore need names of their own. Running it again finds what an earlier
// run copied instead of copying it twice.
//
// Every conflict is found before the first write: roles that would share a
// name in one place, a role that already exists with other grants, rows of a
// team in a run without [SpatieOptions.WithTeams].
//
// Two names are the same name where the name column of the PBAC roles holds
// them equal, which on MySQL and MariaDB usually ignores case.
//
// With teams, a role of a team and a global role keep the key they had in
// spatie's table, so that key has to be of the type the PBAC keys are. A
// global role that a model holds in a team also becomes that team's role of
// the same name, which the model is assigned instead.
func MigrateFromSpatie(ctx context.Context, options SpatieOptions) (SpatieResult, error) {
	p := From(ctx)

	return p.migrateFromSpatie(p.storage(ctx), options)
}

func (p *PBAC) migrateFromSpatie(ctx context.Context, options SpatieOptions) (SpatieResult, error) {
	run := spatieRun{pbac: p, options: options}

	return run.run(db.Writer(ctx))
}

type spatieRun struct {
	pbac    *PBAC
	options SpatieOptions
	result  SpatieResult

	// roles maps a source role, by its key as text, to the PBAC role it
	// becomes.
	roles map[string]*importedRole
	// copies lists, per global source role, the teams it is held in.
	copies map[string][]*teamCopy
	// allocated is the highest role key handed out so far in a run that
	// keeps integer source keys.
	allocated int64
	// asRoleName writes a name in SQL so that it compares the way the name
	// column of the PBAC roles does.
	asRoleName func(name string) string
}

// importedRole is where a source role goes: the source role whose key and
// definition it takes, its team, and the PBAC role once it is written.
type importedRole struct {
	source Key
	team   any
	target any
}

// teamCopy is a team's own role for a global role that is held in the team.
type teamCopy struct {
	team   any
	name   string
	target any
}

func (r *spatieRun) run(ctx context.Context) (SpatieResult, error) {
	if err := r.guardAgainstOverlap(); err != nil {
		return r.result, err
	}
	if err := r.guardAgainstMissingTables(ctx); err != nil {
		return r.result, err
	}

	err := db.Transaction(ctx, func(ctx context.Context) error {
		if err := r.steps(ctx); err != nil {
			return err
		}
		if !r.options.Commit {
			return errDryRun
		}

		return nil
	})
	ForgetCached(ctx)
	if err != nil && !errors.Is(err, errDryRun) {
		return r.result, &SpatieError{Reason: "Migration aborted: " + err.Error(), Err: err}
	}
	r.result.Committed = r.options.Commit

	return r.result, nil
}

func (r *spatieRun) steps(ctx context.Context) (err error) {
	collapse, err := r.shouldCollapseDirectPermissions(ctx)
	if err != nil {
		return err
	}
	if err := r.plan(ctx, collapse); err != nil {
		return err
	}

	if r.result.Permissions, err = r.migratePermissions(ctx); err != nil {
		return err
	}
	if r.result.Roles, err = r.migrateRoles(ctx); err != nil {
		return err
	}
	if r.result.RolePermissions, err = r.migrateRolePermissions(ctx); err != nil {
		return err
	}
	if r.result.RoleAssignments, err = r.migrateRoleAssignments(ctx); err != nil {
		return err
	}
	if collapse {
		if r.result.DirectPermissions, err = r.collapseDirectPermissions(ctx); err != nil {
			return err
		}
	}

	return r.alignRoleSequence(ctx)
}

// plan checks everything that can stop the run, and decides which PBAC role
// each source role becomes. It only reads.
func (r *spatieRun) plan(ctx context.Context, collapse bool) error {
	if r.options.WithTeams && r.options.TeamType == "" {
		return errors.New("pass the morph type of the team model with -team-type; -with-teams needs it")
	}
	if err := r.validateTeamColumns(ctx, collapse); err != nil {
		return err
	}
	if !r.options.WithTeams {
		if err := r.rejectTeamRows(ctx, collapse); err != nil {
			return err
		}
	}
	if r.keepsSourceKeys() && r.options.Commit && db.From(ctx).Dialect() == db.Postgres {
		// Other inserts wait until the copied keys and the sequence agree.
		table := db.From(ctx).Dialect().Quote(r.pbac.config.Tables.Roles)
		if _, err := db.Exec(ctx, "LOCK TABLE "+table+" IN SHARE ROW EXCLUSIVE MODE"); err != nil {
			return err
		}
	}

	if err := r.readNameCollation(ctx); err != nil {
		return err
	}
	conflicts, guardConflicts, err := r.planRoles(ctx)
	if err != nil {
		return err
	}
	if collapse {
		direct, err := r.directRoleConflicts(ctx)
		if err != nil {
			return err
		}
		conflicts = append(conflicts, direct...)
	}
	conflicts = append(conflicts, guardConflicts...)
	if len(conflicts) > 0 {
		slices.Sort(conflicts)
		message := "conflicting roles: " + strings.Join(slices.Compact(conflicts), ", ")
		if len(guardConflicts) != 0 {
			message += ". Use -guard to select one guard, -guard-prefix to prefix names, or -merge-guards to allow the merges."
		}

		return errors.New(message)
	}

	return nil
}

// keepsSourceKeys reports whether a role keeps the key it had in spatie's
// table.
func (r *spatieRun) keepsSourceKeys() bool {
	return r.options.WithTeams
}

// keptKey returns a source role's key as the PBAC roles store it, and false
// for a key their key column can't hold.
func (r *spatieRun) keptKey(source Key) (Key, bool) {
	text := source.String()
	switch r.pbac.config.Keys.Primary {
	case KeyUUID:
		return TextKey(text), isUUID(text)
	case KeyULID:
		return TextKey(text), isULID(text)
	default:
		// A driver may return an integer column as text.
		id, err := strconv.ParseInt(text, 10, 64)

		return IntKey(id), err == nil
	}
}

func isUUID(text string) bool {
	if len(text) != 36 {
		return false
	}
	for i, c := range []byte(text) {
		hyphen := i == 8 || i == 13 || i == 18 || i == 23
		if hyphen != (c == '-') || !hyphen && !strings.ContainsRune("0123456789abcdefABCDEF", rune(c)) {
			return false
		}
	}

	return true
}

func isULID(text string) bool {
	if len(text) != 26 {
		return false
	}
	for _, c := range strings.ToUpper(text) {
		if !strings.ContainsRune("0123456789ABCDEFGHJKMNPQRSTVWXYZ", c) {
			return false
		}
	}

	return true
}

// sqliteCollation finds the collation of the name column in the statement
// that created a table, where SQLite alone records it.
var sqliteCollation = regexp.MustCompile("(?i)\\bname\\b[^,(]+(?:\\([^()]+\\)[^,]*)?(?:(?:default|check|as)\\s*(?:\\(.*?\\))?[^,]*)*collate\\s+[\"'`]?(\\w+)")

// readNameCollation sets asRoleName. The run finds and creates roles through
// the name column of the PBAC roles, so the names that column holds equal
// are one role, whatever Go's comparison says of them.
func (r *spatieRun) readNameCollation(ctx context.Context) error {
	table, d := r.pbac.config.Tables.Roles, db.From(ctx).Dialect()
	switch d {
	case db.Postgres:
		// regcollation writes the collation as SQL: quoted, with its schema.
		collation, err := db.SelectOne[*string](ctx,
			"SELECT attcollation::regcollation::text FROM pg_attribute WHERE attrelid = ?::regclass AND attname = 'name'", d.Quote(table))
		if err != nil {
			return err
		}
		r.asRoleName = func(name string) string {
			if collation == nil || *collation == "-" {
				return "(" + name + ")"
			}

			return "(" + name + ") COLLATE " + *collation
		}
	case db.MySQL, db.MariaDB:
		collation, err := db.SelectOne[*string](ctx,
			"SELECT COLLATION_NAME FROM information_schema.COLUMNS WHERE TABLE_SCHEMA = DATABASE() AND TABLE_NAME = ? AND COLUMN_NAME = 'name'", table)
		if err != nil {
			return err
		}
		native := "binary"
		if collation != nil {
			native = *collation
		}
		charset, _, _ := strings.Cut(native, "_")
		r.asRoleName = func(name string) string {
			return "(CONVERT(" + name + " USING " + d.Quote(charset) + ")) COLLATE " + d.Quote(native)
		}
	default:
		statement, err := db.SelectOne[string](ctx, "SELECT sql FROM sqlite_master WHERE type = 'table' AND name = ?", table)
		if err != nil {
			return err
		}
		collation := "binary"
		if match := sqliteCollation.FindStringSubmatch(statement); match != nil {
			collation = match[1]
		}
		r.asRoleName = func(name string) string { return "(" + name + ") COLLATE " + d.Quote(collation) }
	}

	return nil
}

// sourceName is the name a source role gets, written in SQL over a row of
// spatie's roles and compared the way the PBAC roles compare names. It says
// in SQL what prefix says in Go.
func (r *spatieRun) sourceName(ctx context.Context) string {
	name := "name"
	if r.options.GuardPrefix {
		prefixed := "guard_name || ':' || name"
		if d := db.From(ctx).Dialect(); d == db.MySQL || d == db.MariaDB {
			prefixed = "CONCAT(guard_name, ':', name)"
		}
		name = "CASE WHEN guard_name IS NULL OR guard_name = '' THEN name ELSE " + prefixed + " END"
	}

	return r.asRoleName(name)
}

// sourceRolesNamed returns the source roles the run selects whose name the
// PBAC roles hold equal to name, in key order.
func (r *spatieRun) sourceRolesNamed(ctx context.Context, name string) ([]spatieRow, error) {
	table := r.options.Source.Roles
	columns := "id"
	hasTeam, err := r.hasTeamColumn(ctx, table)
	if err != nil {
		return nil, err
	}
	d := db.From(ctx).Dialect()
	if hasTeam {
		columns += ", " + d.Quote(r.options.TeamColumn) + " AS team"
	}
	query, args := fmt.Sprintf("SELECT %s FROM %s WHERE %s = ?", columns, d.Quote(table), r.sourceName(ctx)), []any{name}
	if r.options.Guard != "" {
		query, args = query+" AND guard_name = ?", append(args, r.options.Guard)
	}

	return db.Select[spatieRow](ctx, query+" ORDER BY id", args...)
}

// sourceSpellings returns, per source role, the one spelling that stands for
// every name the PBAC roles hold equal to the role's own.
func (r *spatieRun) sourceSpellings(ctx context.Context) (map[string]string, error) {
	query, args := fmt.Sprintf("SELECT DISTINCT %s AS spelling FROM %s", r.sourceName(ctx), db.From(ctx).Dialect().Quote(r.options.Source.Roles)), []any{}
	if r.options.Guard != "" {
		query, args = query+" WHERE guard_name = ?", append(args, r.options.Guard)
	}
	names, err := db.Select[string](ctx, query, args...)
	if err != nil {
		return nil, err
	}

	spellings := map[string]string{}
	for _, name := range names {
		roles, err := r.sourceRolesNamed(ctx, name)
		if err != nil {
			return nil, err
		}
		for _, role := range roles {
			spellings[role.ID.String()] = name
		}
	}

	return spellings, nil
}

func (r *spatieRun) guardAgainstOverlap() error {
	source, target := r.options.Source, r.pbac.config.Tables
	for _, pair := range [][3]string{
		{"roles", source.Roles, target.Roles},
		{"permissions", source.Permissions, target.Permissions},
		{"role_has_permissions", source.RoleHasPermissions, target.RoleHasPermissions},
		{"model_has_roles", source.ModelHasRoles, target.ModelHasRoles},
	} {
		if pair[1] == pair[2] {
			return &SpatieError{Reason: fmt.Sprintf(
				"Source and target tables overlap on [%s]. Rename the PBAC tables in pbac.Config.Tables before running this command.",
				pair[0],
			)}
		}
	}

	return nil
}

func (r *spatieRun) guardAgainstMissingTables(ctx context.Context) error {
	source, target := r.options.Source, r.pbac.config.Tables
	for _, table := range []string{source.Roles, source.Permissions, source.RoleHasPermissions, source.ModelHasRoles} {
		exists, err := schema.HasTable(ctx, table)
		if err != nil {
			return err
		}
		if !exists {
			return &SpatieError{Reason: fmt.Sprintf("Source table [%s] does not exist.", table)}
		}
	}
	for _, table := range []string{target.Roles, target.Permissions, target.RoleHasPermissions, target.ModelHasRoles} {
		exists, err := schema.HasTable(ctx, table)
		if err != nil {
			return err
		}
		if !exists {
			return &SpatieError{Reason: fmt.Sprintf("Target table [%s] does not exist. Run migrate first.", table)}
		}
	}

	return nil
}

// validateTeamColumns stops a run that would misread the source's teams: one
// that needs the team column where there is none, and one whose source has a
// unique key over a column the run doesn't know, which is most likely a team
// column under another name.
func (r *spatieRun) validateTeamColumns(ctx context.Context, collapse bool) error {
	team := r.options.TeamColumn
	for _, source := range []struct {
		table    string
		known    []string
		required bool
	}{
		{r.options.Source.Roles, []string{"id", "name", "guard_name"}, r.options.WithTeams},
		{r.options.Source.ModelHasRoles, []string{"role_id", "model_type", "model_id"}, r.options.WithTeams},
		{r.options.Source.ModelHasPermissions, []string{"permission_id", "model_type", "model_id"}, r.options.WithTeams && collapse},
	} {
		if source.table == r.options.Source.ModelHasPermissions && !collapse {
			continue
		}
		hasTeam, err := r.hasTeamColumn(ctx, source.table)
		if err != nil {
			return err
		}
		if source.required && !hasTeam {
			return fmt.Errorf("team column [%s] does not exist on source table [%s]; pass the source's team column with -team-column", team, source.table)
		}
		indexes, err := schema.Indexes(ctx, source.table)
		if err != nil {
			return err
		}
		for _, index := range indexes {
			if !index.Primary && !index.Unique {
				continue
			}
			for _, column := range index.Columns {
				if column != team && !slices.Contains(source.known, column) {
					return fmt.Errorf(
						"unresolved team column on source table [%s]: its key [%s] includes [%s]; pass the source's team column with -team-column",
						source.table, index.Name, column,
					)
				}
			}
		}
	}

	return nil
}

// rejectTeamRows stops a run without teams that selects a row of a team: as
// a global role it would count in every team.
func (r *spatieRun) rejectTeamRows(ctx context.Context, collapse bool) error {
	team := r.options.TeamColumn
	reject := func(table string, rows *db.Query, column string) error {
		hasTeam, err := r.hasTeamColumn(ctx, table)
		if err != nil || !hasTeam {
			return err
		}
		found, err := rows.WhereNotNull(column).Exists(ctx)
		if err != nil || !found {
			return err
		}

		return fmt.Errorf("team-scoped rows in [%s] require -with-teams and -team-type to keep their team", table)
	}

	source := r.options.Source
	if err := reject(source.Roles, r.guarded(db.Table(source.Roles), "guard_name"), team); err != nil {
		return err
	}
	memberships := db.Table(source.ModelHasRoles+" as pivot").
		Join(source.Roles+" as source_role", "source_role.id", "=", "pivot.role_id")
	if err := reject(source.ModelHasRoles, r.guarded(memberships, "source_role.guard_name"), "pivot."+team); err != nil {
		return err
	}
	if !collapse {
		return nil
	}
	direct := db.Table(source.ModelHasPermissions+" as m").
		Join(source.Permissions+" as p", "p.id", "=", "m.permission_id")

	return reject(source.ModelHasPermissions, r.guarded(direct, "p.guard_name"), "m."+team)
}

func (r *spatieRun) guarded(q *db.Query, column string) *db.Query {
	if r.options.Guard == "" {
		return q
	}

	return q.WhereEq(column, r.options.Guard)
}

// raw holds a column's value as the driver returned it, so a timestamp or a
// key is written to the PBAC tables exactly as spatie stored it.
type raw struct {
	value any
}

func (v *raw) Scan(src any) error {
	if b, ok := src.([]byte); ok {
		src = string(b)
	}
	v.value = src

	return nil
}

func (v raw) Value() (driver.Value, error) { return v.value, nil }

// spatieRow is a row of spatie's roles or permissions table.
type spatieRow struct {
	ID        Key     `db:"id"`
	Name      string  `db:"name"`
	GuardName *string `db:"guard_name"`
	CreatedAt raw     `db:"created_at"`
	UpdatedAt raw     `db:"updated_at"`
	Team      raw     `db:"team"`
}

// spatieLink is a row of spatie's role_has_permissions, model_has_roles or
// model_has_permissions table.
type spatieLink struct {
	RoleID       Key    `db:"role_id"`
	PermissionID Key    `db:"permission_id"`
	ModelType    string `db:"model_type"`
	ModelID      raw    `db:"model_id"`
	Team         raw    `db:"team"`
}

// sourceRows reads table's roles or permissions in key order, with the team
// column when it has one.
func (r *spatieRun) sourceRows(ctx context.Context, table string, filtered bool) ([]spatieRow, bool, error) {
	columns := []string{"id", "name", "guard_name", "created_at", "updated_at"}
	hasTeam, err := r.hasTeamColumn(ctx, table)
	if err != nil {
		return nil, false, err
	}
	if hasTeam {
		columns = append(columns, r.options.TeamColumn+" as team")
	}
	query := db.Table(table).Select(columns...).OrderBy("id")
	if filtered && r.options.Guard != "" {
		query = query.WhereEq("guard_name", r.options.Guard)
	}
	rows, err := query.Get[spatieRow](ctx)

	return rows, hasTeam, err
}

func (r *spatieRun) hasTeamColumn(ctx context.Context, table string) (bool, error) {
	if r.options.TeamColumn == "" {
		return false, nil
	}

	return schema.HasColumn(ctx, table, r.options.TeamColumn)
}

func (r *spatieRun) migratePermissions(ctx context.Context) (int, error) {
	rows, _, err := r.sourceRows(ctx, r.options.Source.Permissions, true)
	if err != nil {
		return 0, err
	}
	for _, row := range rows {
		unique := db.Values{"name": r.prefix(row.Name, row.GuardName)}
		if err := r.upsert(ctx, r.pbac.config.Tables.Permissions, unique, timestamps(row), true); err != nil {
			return 0, err
		}
	}

	return len(rows), nil
}

// teamOf returns the team a source row belongs to in a run with teams, and
// nil otherwise and for a row of no team.
func (r *spatieRun) teamOf(team raw) any {
	if !r.options.WithTeams {
		return nil
	}

	return team.value
}

// place is the unique key of a role named name in team, or among the global
// roles for a nil team.
func (r *spatieRun) place(name string, team any) db.Values {
	if team == nil {
		return db.Values{"name": name, "context_type": nil, "context_id": nil}
	}

	return db.Values{"name": name, "context_type": r.options.TeamType, "context_id": fmt.Sprint(team)}
}

// sourceGrants returns the source permissions each source role grants,
// sorted. Roles and permissions go by the keys they have themselves: a grant
// may spell a key another way where the source holds both spellings equal.
func (r *spatieRun) sourceGrants(ctx context.Context) (map[string][]Key, error) {
	source := r.options.Source
	links, err := db.Table(source.RoleHasPermissions+" as pivot").
		Join(source.Roles+" as source_role", "source_role.id", "=", "pivot.role_id").
		Join(source.Permissions+" as permission", "permission.id", "=", "pivot.permission_id").
		Select("source_role.id as role_id", "permission.id as permission_id").
		OrderBy("permission.id").
		Get[spatieLink](ctx)
	if err != nil {
		return nil, err
	}
	grants := map[string][]Key{}
	for _, link := range links {
		role := link.RoleID.String()
		if !slices.Contains(grants[role], link.PermissionID) {
			grants[role] = append(grants[role], link.PermissionID)
		}
	}

	return grants, nil
}

// matchesGrants reports whether the PBAC role grants exactly the source
// permissions as unconditional grants for every model. With allowNew the role
// may lack some of them, which the run then adds.
func (r *spatieRun) matchesGrants(ctx context.Context, role any, permissions []Key, allowNew bool) (bool, error) {
	cfg := r.pbac.config
	type grant struct {
		Permission Key     `db:"permission"`
		TargetType *raw    `db:"target_type"`
		Target     *raw    `db:"target"`
		Condition  *string `db:"condition"`
	}
	grants, err := db.Table(cfg.Tables.RoleHasPermissions).
		Select(cfg.Columns.PermissionPivotKey+" as permission", "target_type", cfg.Columns.TargetMorphKey+" as target", "condition").
		WhereEq(cfg.Columns.RolePivotKey, role).
		Get[grant](ctx)
	if err != nil {
		return false, err
	}

	var expected []string
	for _, permission := range permissions {
		target, err := r.targetPermission(ctx, permission)
		if err != nil {
			return false, err
		}
		if target == nil {
			if !allowNew {
				return false, nil
			}

			continue
		}
		expected = append(expected, fmt.Sprint(target))
	}

	actual := make([]string, len(grants))
	for i, g := range grants {
		if g.Condition != nil || g.TargetType != nil && g.TargetType.value != nil || g.Target != nil && g.Target.value != nil {
			return false, nil
		}
		actual[i] = g.Permission.String()
		if !slices.Contains(expected, actual[i]) {
			return false, nil
		}
	}
	if allowNew {
		return true, nil
	}
	for _, permission := range expected {
		if !slices.Contains(actual, permission) {
			return false, nil
		}
	}

	return true, nil
}

// roleGroup is the source roles of one name in one team, or among the global
// roles. Its name is the first role's; spelling stands for every name the
// PBAC roles hold equal to it.
type roleGroup struct {
	name     string
	spelling string
	team     any
	copies   []spatieRow
}

// planRoles decides which PBAC role each source role becomes and returns the
// names that conflict.
func (r *spatieRun) planRoles(ctx context.Context) ([]string, []string, error) {
	cfg := r.pbac.config
	r.roles, r.copies = map[string]*importedRole{}, map[string][]*teamCopy{}

	rows, _, err := r.sourceRows(ctx, r.options.Source.Roles, true)
	if err != nil {
		return nil, nil, err
	}
	grants, err := r.sourceGrants(ctx)
	if err != nil {
		return nil, nil, err
	}
	spellings, err := r.sourceSpellings(ctx)
	if err != nil {
		return nil, nil, err
	}

	var groups []*roleGroup
	byPlace := map[[2]string]*roleGroup{}
	for _, row := range rows {
		name, team := r.prefix(row.Name, row.GuardName), r.teamOf(row.Team)
		if r.keepsSourceKeys() {
			if _, kept := r.keptKey(row.ID); !kept {
				kind := map[KeyType]string{KeyUUID: "a UUID", KeyULID: "a ULID"}[cfg.Keys.Primary]
				if kind == "" {
					kind = "an integer"
				}

				return nil, nil, fmt.Errorf(
					"the key %s of the source role [%s] is not %s, which the keys of the PBAC roles are (Keys.Primary); -with-teams keeps the key of every role",
					row.ID, name, kind,
				)
			}
		}
		spelling, known := spellings[row.ID.String()]
		if !known {
			spelling = name
		}
		key := [2]string{spelling, placeKey(team)}
		if byPlace[key] == nil {
			byPlace[key] = &roleGroup{name: name, spelling: spelling, team: team}
			groups = append(groups, byPlace[key])
		}
		byPlace[key].copies = append(byPlace[key].copies, row)
	}

	held, err := r.teamsHeldIn(ctx)
	if err != nil {
		return nil, nil, err
	}

	var conflicts, guardConflicts []string
	for _, group := range groups {
		first := group.copies[0]
		source := first.ID.String()
		wanted := grants[source]

		if r.options.WithTeams {
			// Two global roles of one name can't both keep their key, and two
			// roles of one team can only be one role when they grant the same.
			for _, copy := range group.copies[1:] {
				if group.team == nil || !slices.Equal(grants[copy.ID.String()], wanted) {
					conflicts = append(conflicts, group.name)
				}
			}
		} else {
			if !r.options.MergeGuards {
				if collision := group.guardCollision(); collision != "" {
					guardConflicts = append(guardConflicts, collision)
				}
			}
			wanted = nil
			for _, copy := range group.copies {
				for _, permission := range grants[copy.ID.String()] {
					if !slices.Contains(wanted, permission) {
						wanted = append(wanted, permission)
					}
				}
			}
		}

		existing, err := r.targetKey(ctx, matching(db.Table(cfg.Tables.Roles), r.place(group.name, group.team)))
		if err != nil {
			return nil, nil, err
		}
		if r.keepsSourceKeys() {
			kept, _ := r.keptKey(first.ID)
			taken, err := db.Table(cfg.Tables.Roles).WhereEq("id", kept.bind()).Exists(ctx)
			if err != nil {
				return nil, nil, err
			}
			// The key column of the PBAC roles says whether the role of that
			// name is the one under the kept key: it may hand a key back in
			// another spelling than it took, or tell the two spellings apart.
			same, err := matching(db.Table(cfg.Tables.Roles), r.place(group.name, group.team)).WhereEq("id", kept.bind()).Exists(ctx)
			if err != nil {
				return nil, nil, err
			}
			if (taken || existing != nil) && !same {
				conflicts = append(conflicts, group.name)
			}
		}
		if existing != nil {
			same, err := r.matchesGrants(ctx, existing, wanted, false)
			if err != nil {
				return nil, nil, err
			}
			if !same {
				conflicts = append(conflicts, group.name)
			}
		}

		if r.options.WithTeams && group.team == nil {
			for _, team := range held[source] {
				r.copies[source] = append(r.copies[source], &teamCopy{team: team, name: group.name})

				label := fmt.Sprintf("%s (team %v)", group.name, team)
				if own := byPlace[[2]string{group.spelling, placeKey(team)}]; own != nil && !slices.Equal(grants[own.copies[0].ID.String()], wanted) {
					conflicts = append(conflicts, label)
				}
				existing, err := r.targetKey(ctx, matching(db.Table(cfg.Tables.Roles), r.place(group.name, team)))
				if err != nil {
					return nil, nil, err
				}
				if existing == nil {
					continue
				}
				same, err := r.matchesGrants(ctx, existing, wanted, false)
				if err != nil {
					return nil, nil, err
				}
				if !same {
					conflicts = append(conflicts, label)
				}
			}
		}

		for _, copy := range group.copies {
			r.roles[copy.ID.String()] = &importedRole{source: first.ID, team: group.team}
		}
	}

	return conflicts, guardConflicts, nil
}

func (group *roleGroup) guardCollision() string {
	var guards []string
	for _, row := range group.copies {
		guard := deref(row.GuardName)
		if !slices.Contains(guards, guard) {
			guards = append(guards, guard)
		}
	}
	if len(guards) < 2 {
		return ""
	}
	slices.Sort(guards)
	if guards[0] == "" {
		guards[0] = "<none>"
	}

	return fmt.Sprintf("%s (guards: %s)", group.name, strings.Join(guards, ", "))
}

// placeKey tells a team from the global roles in a map key.
func placeKey(team any) string {
	if team == nil {
		return ""
	}

	return "team:" + fmt.Sprint(team)
}

// teamsHeldIn returns, per source role, the teams its assignments name, in
// order and without duplicates. It stops at an assignment that names another
// team than its role's own, which no place can hold.
func (r *spatieRun) teamsHeldIn(ctx context.Context) (map[string][]any, error) {
	held := map[string][]any{}
	if !r.options.WithTeams {
		return held, nil
	}

	team, source := r.options.TeamColumn, r.options.Source
	type membership struct {
		RoleID   Key `db:"role_id"`
		RoleTeam raw `db:"role_team"`
		Team     raw `db:"team"`
	}
	memberships, err := r.guarded(db.Table(source.ModelHasRoles+" as pivot").
		Join(source.Roles+" as source_role", "source_role.id", "=", "pivot.role_id"), "source_role.guard_name").
		Select("source_role.id as role_id", "source_role."+team+" as role_team", "pivot."+team+" as team").
		WhereNotNull("pivot." + team).
		OrderBy("source_role.id").
		OrderBy("pivot." + team).
		Get[membership](ctx)
	if err != nil {
		return nil, err
	}
	for _, m := range memberships {
		if m.RoleTeam.value != nil {
			if fmt.Sprint(m.RoleTeam.value) != fmt.Sprint(m.Team.value) {
				return nil, fmt.Errorf("role [%s] of team %v is assigned in team %v", m.RoleID, m.RoleTeam.value, m.Team.value)
			}

			continue
		}
		role := m.RoleID.String()
		if !slices.ContainsFunc(held[role], func(t any) bool { return fmt.Sprint(t) == fmt.Sprint(m.Team.value) }) {
			held[role] = append(held[role], m.Team.value)
		}
	}

	return held, nil
}

func (r *spatieRun) migrateRoles(ctx context.Context) (int, error) {
	rows, _, err := r.sourceRows(ctx, r.options.Source.Roles, true)
	if err != nil {
		return 0, err
	}
	for _, row := range rows {
		role := r.roles[row.ID.String()]
		if role.source != row.ID {
			// A second role of one name in one team is the first one's role.
			continue
		}
		var id any
		if r.keepsSourceKeys() {
			kept, _ := r.keptKey(row.ID)
			id = kept.bind()
		}
		role.target, err = r.upsertRole(ctx, r.place(r.prefix(row.Name, row.GuardName), role.team), timestamps(row), id)
		if err != nil {
			return 0, err
		}
	}
	for _, row := range rows {
		role := r.roles[row.ID.String()]
		role.target = r.roles[role.source.String()].target
	}

	// In the order of the source roles, so a rerun hands out the same keys.
	for _, row := range rows {
		for _, copy := range r.copies[row.ID.String()] {
			if copy.target, err = r.upsertRole(ctx, r.place(copy.name, copy.team), nil, nil); err != nil {
				return 0, err
			}
		}
	}

	return len(rows), nil
}

// upsertRole updates the role in place with values, or creates it, under the
// key id when one is given, and returns its key.
func (r *spatieRun) upsertRole(ctx context.Context, place, values db.Values, id any) (any, error) {
	cfg := r.pbac.config
	existing, err := r.targetKey(ctx, matching(db.Table(cfg.Tables.Roles), place))
	if err != nil {
		return nil, err
	}
	if existing != nil {
		if len(values) > 0 {
			_, err = db.Table(cfg.Tables.Roles).WhereEq("id", existing).Update(ctx, values)
		}

		return existing, err
	}

	row := db.Values{}
	maps.Copy(row, place)
	maps.Copy(row, values)
	switch {
	case id != nil:
		row["id"] = id
	case cfg.Keys.Primary != KeyID:
		row["id"] = generateKey(cfg.Keys.Primary).bind()
	case r.keepsSourceKeys():
		// A new role must not take a key that a source role of a later run,
		// such as one of another guard, will want to keep.
		if r.allocated == 0 {
			for _, table := range []string{cfg.Tables.Roles, r.options.Source.Roles} {
				highest, err := db.Table(table).Max[*int64](ctx, "id")
				if err != nil {
					return nil, err
				}
				if highest != nil {
					r.allocated = max(r.allocated, *highest)
				}
			}
		}
		r.allocated++
		row["id"] = r.allocated
	}
	if _, ok := row["id"]; ok {
		return row["id"], db.Table(cfg.Tables.Roles).Insert(ctx, row)
	}
	key, err := db.Table(cfg.Tables.Roles).InsertGetID(ctx, row)

	return key, err
}

// alignRoleSequence moves PostgreSQL's sequence past the keys a run with
// teams has copied, which the sequence didn't hand out. The other databases
// continue after the highest key on their own.
func (r *spatieRun) alignRoleSequence(ctx context.Context) error {
	if !r.keepsSourceKeys() || r.pbac.config.Keys.Primary != KeyID || !r.options.Commit || db.From(ctx).Dialect() != db.Postgres {
		return nil
	}
	table := r.pbac.config.Tables.Roles
	sequence, err := db.SelectOne[*string](ctx, "SELECT pg_get_serial_sequence(?, 'id')", db.From(ctx).Dialect().Quote(table))
	if err != nil || sequence == nil {
		return err
	}
	highest, err := db.Table(table).Max[*int64](ctx, "id")
	if err != nil || highest == nil {
		return err
	}
	last, err := db.SelectOne[*int64](ctx, "SELECT pg_sequence_last_value(?::regclass)", *sequence)
	if err != nil || last != nil && *last >= *highest {
		return err
	}
	// Restarting is undone with the transaction, unlike setval.
	_, err = db.Exec(ctx, fmt.Sprintf("ALTER SEQUENCE %s RESTART WITH %d", *sequence, *highest+1))

	return err
}

// roleLinks reads the rows of table that refer to a source role, each under
// the key the role itself has: the source's key column decides which role a
// row means, whatever spelling the row has.
func (r *spatieRun) roleLinks(ctx context.Context, table string, columns ...string) ([]spatieLink, error) {
	hasTeam, err := r.hasTeamColumn(ctx, table)
	if err != nil {
		return nil, err
	}
	selected := []string{"source_role.id as role_id"}
	for _, column := range columns {
		selected = append(selected, "pivot."+column)
	}
	if hasTeam {
		selected = append(selected, "pivot."+r.options.TeamColumn+" as team")
	}

	return db.Table(table+" as pivot").
		Join(r.options.Source.Roles+" as source_role", "source_role.id", "=", "pivot.role_id").
		Select(selected...).
		OrderBy("source_role.id").
		Get[spatieLink](ctx)
}

func (r *spatieRun) migrateRolePermissions(ctx context.Context) (int, error) {
	links, err := r.roleLinks(ctx, r.options.Source.RoleHasPermissions, "permission_id")
	if err != nil {
		return 0, err
	}
	count := 0
	for _, link := range links {
		role := r.roles[link.RoleID.String()]
		permission, err := r.targetPermission(ctx, link.PermissionID)
		if err != nil {
			return 0, err
		}
		if role == nil || permission == nil {
			continue
		}
		// A team's own role for a global role grants what the global one does.
		destinations := []any{role.target}
		for _, copy := range r.copies[link.RoleID.String()] {
			destinations = append(destinations, copy.target)
		}
		for _, destination := range destinations {
			if err := r.importGrant(ctx, destination, permission); err != nil {
				return 0, err
			}
		}
		count++
	}

	return count, nil
}

func (r *spatieRun) importGrant(ctx context.Context, role, permission any) error {
	return r.pbac.ensureGrant(ctx, role, permission, nil, nil)
}

func (r *spatieRun) importAssignment(ctx context.Context, role any, link spatieLink, source string, reference Key) error {
	if err := r.validateHolderKey(ctx, link, source, reference); err != nil {
		return err
	}
	columns := r.pbac.config.Columns

	return r.upsert(ctx, r.pbac.config.Tables.ModelHasRoles, db.Values{
		columns.RolePivotKey:  role,
		"model_type":          link.ModelType,
		columns.ModelMorphKey: link.ModelID.value,
	}, nil, false)
}

func (r *spatieRun) validateHolderKey(ctx context.Context, link spatieLink, source string, reference Key) error {
	key, err := KeyOf(link.ModelID.value)
	if err != nil || !fitsMorphKey(ctx, key, r.pbac.config.Keys.ModelMorph) {
		return fmt.Errorf("PBAC holder key %q in source table [%s], reference [%s], cannot be stored exactly",
			fmt.Sprint(link.ModelID.value), source, reference)
	}

	return nil
}

func (r *spatieRun) migrateRoleAssignments(ctx context.Context) (int, error) {
	links, err := r.roleLinks(ctx, r.options.Source.ModelHasRoles, "model_type", "model_id")
	if err != nil {
		return 0, err
	}
	count := 0
	for _, link := range links {
		role := r.roles[link.RoleID.String()]
		if role == nil {
			continue
		}
		target := role.target
		if team := r.teamOf(link.Team); role.team == nil && team != nil {
			for _, copy := range r.copies[link.RoleID.String()] {
				if fmt.Sprint(copy.team) == fmt.Sprint(team) {
					target = copy.target
				}
			}
		}
		if err := r.importAssignment(ctx, target, link, r.options.Source.ModelHasRoles, link.RoleID); err != nil {
			return 0, err
		}
		count++
	}

	return count, nil
}

func (r *spatieRun) shouldCollapseDirectPermissions(ctx context.Context) (bool, error) {
	if !r.options.CollapseDirectPermissions || r.options.Source.ModelHasPermissions == "" {
		return false, nil
	}

	return schema.HasTable(ctx, r.options.Source.ModelHasPermissions)
}

// directPermissions reads the direct permissions the run selects, by model.
func (r *spatieRun) directPermissions(ctx context.Context) ([]spatieLink, error) {
	source := r.options.Source
	columns := []string{"m.model_id", "m.permission_id", "m.model_type"}
	hasTeam, err := r.hasTeamColumn(ctx, source.ModelHasPermissions)
	if err != nil {
		return nil, err
	}
	if hasTeam {
		columns = append(columns, "m."+r.options.TeamColumn+" as team")
	}
	query := db.Table(source.ModelHasPermissions+" as m").
		Join(source.Permissions+" as p", "p.id", "=", "m.permission_id").
		Select(columns...).
		OrderBy("m.model_id").
		OrderBy("m.permission_id")

	return r.guarded(query, "p.guard_name").Get[spatieLink](ctx)
}

// directRoleName is the name of the role that holds a model's direct
// permissions of team.
func directRoleName(link spatieLink, team any) string {
	name := fmt.Sprintf("user:%v", link.ModelID.value)
	if team != nil {
		name += fmt.Sprintf(":team:%v", team)
	}

	return name
}

// sharedDirectRoleNames returns the names that the roles for the direct
// permissions of more than one model would get in one place. The database
// builds the names as directRoleName does and groups them the way the PBAC
// roles compare names; the models stay apart byte for byte.
func (r *spatieRun) sharedDirectRoleNames(ctx context.Context) ([]string, error) {
	d, source := db.From(ctx).Dialect(), r.options.Source
	mysql := d == db.MySQL || d == db.MariaDB
	exact := func(column string) string {
		column = "m." + d.Quote(column)
		switch {
		case mysql:
			return "BINARY CONVERT(" + column + " USING utf8mb4)"
		case d == db.Postgres:
			return "CAST(" + column + ` AS TEXT) COLLATE "C"`
		default:
			return "CAST(" + column + " AS TEXT) COLLATE BINARY"
		}
	}
	team := "NULL"
	if r.options.WithTeams {
		team = exact(r.options.TeamColumn)
	}
	name := "'user:' || model_id || CASE WHEN team_id IS NULL THEN '' ELSE ':team:' || team_id END"
	if mysql {
		name = "CONCAT('user:', model_id, CASE WHEN team_id IS NULL THEN '' ELSE CONCAT(':team:', team_id) END)"
	}
	guard, args := "", []any{}
	if r.options.Guard != "" {
		guard, args = " WHERE p.guard_name = ?", append(args, r.options.Guard)
	}
	grouped := r.asRoleName("role_name")

	return db.Select[string](ctx, fmt.Sprintf(
		`SELECT %[1]s AS name FROM (
			SELECT holders.*, %[2]s AS role_name FROM (
				SELECT DISTINCT %[3]s AS model_type, %[4]s AS model_id, %[5]s AS team_id
				FROM %[6]s m JOIN %[7]s p ON p.id = m.permission_id%[8]s
			) holders
		) principals GROUP BY %[1]s, team_id HAVING COUNT(*) > 1`,
		grouped, name, exact("model_type"), exact("model_id"), team,
		d.Quote(source.ModelHasPermissions), d.Quote(source.Permissions), guard,
	), args...)
}

// directRoleConflicts returns the names of the roles for direct permissions
// that can't be created: two models that would share one, a name a source
// role already has in that place, and an existing role that isn't the one an
// earlier run made for the same model.
func (r *spatieRun) directRoleConflicts(ctx context.Context) ([]string, error) {
	cfg := r.pbac.config
	links, err := r.directPermissions(ctx)
	if err != nil {
		return nil, err
	}

	type holder struct {
		link        spatieLink
		team        any
		permissions []Key
	}
	var holders []*holder
	byIdentity := map[[3]string]*holder{}
	for _, link := range links {
		if err := r.validateHolderKey(ctx, link, r.options.Source.ModelHasPermissions, link.PermissionID); err != nil {
			return nil, err
		}
		team := r.teamOf(link.Team)
		identity := [3]string{link.ModelType, fmt.Sprint(link.ModelID.value), placeKey(team)}
		if byIdentity[identity] == nil {
			byIdentity[identity] = &holder{link: link, team: team}
			holders = append(holders, byIdentity[identity])
		}
		byIdentity[identity].permissions = append(byIdentity[identity].permissions, link.PermissionID)
	}

	conflicts, err := r.sharedDirectRoleNames(ctx)
	if err != nil {
		return nil, err
	}
	for _, h := range holders {
		name := directRoleName(h.link, h.team)
		sourceRoles, err := r.sourceRolesNamed(ctx, name)
		if err != nil {
			return nil, err
		}
		if slices.ContainsFunc(sourceRoles, func(role spatieRow) bool {
			if placeKey(r.teamOf(role.Team)) == placeKey(h.team) {
				return true
			}

			return slices.ContainsFunc(r.copies[role.ID.String()], func(copy *teamCopy) bool { return placeKey(copy.team) == placeKey(h.team) })
		}) {
			conflicts = append(conflicts, name)

			continue
		}

		existing, err := r.targetKey(ctx, matching(db.Table(cfg.Tables.Roles), r.place(name, h.team)))
		if err != nil {
			return nil, err
		}
		if existing == nil {
			continue
		}
		members := db.Table(cfg.Tables.ModelHasRoles).WhereEq(cfg.Columns.RolePivotKey, existing)
		total, err := members.Count(ctx)
		if err != nil {
			return nil, err
		}
		owned, err := db.Table(cfg.Tables.ModelHasRoles).
			WhereEq(cfg.Columns.RolePivotKey, existing).
			WhereEq("model_type", h.link.ModelType).
			WhereEq(cfg.Columns.ModelMorphKey, h.link.ModelID.value).
			Exists(ctx)
		if err != nil {
			return nil, err
		}
		same := false
		if total == 1 && owned {
			if same, err = r.matchesGrants(ctx, existing, h.permissions, true); err != nil {
				return nil, err
			}
		}
		if !same {
			conflicts = append(conflicts, name)
		}
	}

	return conflicts, nil
}

func (r *spatieRun) collapseDirectPermissions(ctx context.Context) (int, error) {
	links, err := r.directPermissions(ctx)
	if err != nil {
		return 0, err
	}
	now := db.Values{"created_at": db.Raw("CURRENT_TIMESTAMP"), "updated_at": db.Raw("CURRENT_TIMESTAMP")}
	count := 0
	for _, link := range links {
		permission, err := r.targetPermission(ctx, link.PermissionID)
		if err != nil {
			return 0, err
		}
		if permission == nil {
			continue
		}

		team := r.teamOf(link.Team)
		place := r.place(directRoleName(link, team), team)
		role, err := r.targetKey(ctx, matching(db.Table(r.pbac.config.Tables.Roles), place))
		if err != nil {
			return 0, err
		}
		if role == nil {
			if role, err = r.upsertRole(ctx, place, now, nil); err != nil {
				return 0, err
			}
		}
		if err := r.importGrant(ctx, role, permission); err != nil {
			return 0, err
		}
		if err := r.importAssignment(ctx, role, link, r.options.Source.ModelHasPermissions, link.PermissionID); err != nil {
			return 0, err
		}
		count++
	}

	return count, nil
}

// targetPermission returns the key of the PBAC permission a spatie
// permission was copied to, or nil when it wasn't.
func (r *spatieRun) targetPermission(ctx context.Context, id Key) (any, error) {
	row, _, err := r.sourceRowByID(ctx, r.options.Source.Permissions, id)
	if err != nil || row == nil {
		return nil, err
	}

	return r.targetKey(ctx, db.Table(r.pbac.config.Tables.Permissions).WhereEq("name", r.prefix(row.Name, row.GuardName)))
}

func (r *spatieRun) sourceRowByID(ctx context.Context, table string, id Key) (*spatieRow, bool, error) {
	columns := []string{"id", "name", "guard_name"}
	hasTeam, err := r.hasTeamColumn(ctx, table)
	if err != nil {
		return nil, false, err
	}
	if hasTeam {
		columns = append(columns, r.options.TeamColumn+" as team")
	}
	rows, err := db.Table(table).Select(columns...).WhereEq("id", id.bind()).Limit(1).Get[spatieRow](ctx)
	if err != nil || len(rows) == 0 {
		return nil, hasTeam, err
	}

	return &rows[0], hasTeam, nil
}

func (r *spatieRun) targetKey(ctx context.Context, query *db.Query) (any, error) {
	keys, err := query.Limit(1).Pluck[Key](ctx, "id")
	if err != nil || len(keys) == 0 {
		return nil, err
	}

	return keys[0].bind(), nil
}

// upsert updates the row of table that unique matches with values, or
// inserts unique and values together. NULL in unique matches NULL.
func (r *spatieRun) upsert(ctx context.Context, table string, unique, values db.Values, primary bool) error {
	exists, err := matching(db.Table(table), unique).Exists(ctx)
	if err != nil {
		return err
	}
	if exists {
		if len(values) == 0 {
			return nil
		}
		_, err := matching(db.Table(table), unique).Update(ctx, values)

		return err
	}

	row := db.Values{}
	for column, value := range unique {
		row[column] = value
	}
	for column, value := range values {
		row[column] = value
	}
	if key := generateKey(r.pbac.config.Keys.Primary); primary && !key.IsZero() {
		row["id"] = key.bind()
	}

	return db.Table(table).Insert(ctx, row)
}

// matching limits q to the rows whose columns hold values, comparing NULL as
// IS NULL.
func matching(q *db.Query, values db.Values) *db.Query {
	for column, value := range values {
		if value == nil {
			q = q.WhereNull(column)
		} else {
			q = q.WhereEq(column, value)
		}
	}

	return q
}

func timestamps(row spatieRow) db.Values {
	values := db.Values{}
	if row.CreatedAt.value != nil {
		values["created_at"] = row.CreatedAt.value
	}
	if row.UpdatedAt.value != nil {
		values["updated_at"] = row.UpdatedAt.value
	}

	return values
}

func (r *spatieRun) prefix(name string, guard *string) string {
	if !r.options.GuardPrefix || guard == nil || *guard == "" {
		return name
	}

	return *guard + ":" + name
}

// migrateFromSpatie is pbac:migrate-from-spatie, registered only while
// PBAC_ENABLE_SPATIE_MIGRATION_COMMAND is on.
type migrateFromSpatie struct {
	pbac       *PBAC
	options    SpatieOptions
	connection string
}

func (*migrateFromSpatie) Name() string { return "pbac:migrate-from-spatie" }
func (*migrateFromSpatie) Description() string {
	return "Migrate spatie/laravel-permission data into the PBAC tables"
}

func (c *migrateFromSpatie) Flags(flags *flag.FlagSet) {
	defaults := DefaultSpatieOptions()
	flags.StringVar(&c.connection, "connection", "", "Database `connection` to operate on (defaults to the application's default)")
	flags.StringVar(&c.options.Source.Roles, "roles", defaults.Source.Roles, "Source spatie roles `table`")
	flags.StringVar(&c.options.Source.Permissions, "permissions", defaults.Source.Permissions, "Source spatie permissions `table`")
	flags.StringVar(&c.options.Source.RoleHasPermissions, "role-permissions", defaults.Source.RoleHasPermissions, "Source role_has_permissions `table`")
	flags.StringVar(&c.options.Source.ModelHasRoles, "model-roles", defaults.Source.ModelHasRoles, "Source model_has_roles `table`")
	flags.StringVar(&c.options.Source.ModelHasPermissions, "model-permissions", defaults.Source.ModelHasPermissions, "Source model_has_permissions `table` (empty skips direct permissions)")
	flags.StringVar(&c.options.TeamColumn, "team-column", defaults.TeamColumn, "Spatie team `column` on roles, model_has_roles and model_has_permissions")
	flags.StringVar(&c.options.Guard, "guard", "", "Only migrate rows whose guard_name is `guard` (otherwise every guard)")
	flags.BoolVar(&c.options.GuardPrefix, "guard-prefix", false, `Prefix permission and role names with "<guard>:"`)
	flags.BoolVar(&c.options.MergeGuards, "merge-guards", false, "Allow roles from different guards to merge by name in a flat import")
	flags.BoolVar(&c.options.WithTeams, "with-teams", false, "Keep each team's roles as roles of that team (needs -team-type)")
	flags.StringVar(&c.options.TeamType, "team-type", "", "Morph `type` of the team model, the context type of the roles of a team")
	flags.BoolVar(&c.options.CollapseDirectPermissions, "collapse-direct-permissions", false, `Turn model_has_permissions into per-model roles named "user:<id>", or "user:<id>:team:<team>" in a team`)
	flags.BoolVar(&c.options.Commit, "commit", false, "Keep the result. Without it, the run is a dry run in a rolled-back transaction")
}

func (c *migrateFromSpatie) Run(ctx context.Context, out *console.Console) error {
	if c.connection != "" {
		ctx = db.Connection(ctx, c.connection)
	} else {
		ctx = c.pbac.storage(ctx)
	}
	if c.options.Commit {
		out.Info("Running migration in COMMIT mode.")
	} else {
		out.Info("Running migration in DRY-RUN mode (use -commit to persist).")
	}

	result, err := c.pbac.migrateFromSpatie(ctx, c.options)
	if err != nil {
		return err
	}

	out.Table([]string{"Step", "Rows processed"}, [][]string{
		{"permissions", strconv.Itoa(result.Permissions)},
		{"roles", strconv.Itoa(result.Roles)},
		{"role_has_permissions", strconv.Itoa(result.RolePermissions)},
		{"model_has_roles", strconv.Itoa(result.RoleAssignments)},
		{"direct_permissions → roles", strconv.Itoa(result.DirectPermissions)},
	})
	if result.Committed {
		out.Success("Migration complete.")
	} else {
		out.Warn("Dry-run finished. Re-run with -commit to persist.")
	}

	return nil
}
