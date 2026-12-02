package pbac

import (
	"context"
	"database/sql/driver"
	"errors"
	"flag"
	"fmt"
	"net/http"
	"strconv"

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
	// WithTeams carries each team over as the role's organisation.
	WithTeams bool
	// CollapseDirectPermissions turns each model's direct permissions into a
	// role of its own, named user:<model key>, assigned to that model.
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

// SpatieError is a run of [MigrateFromSpatie] that couldn't start, or that
// failed and left the PBAC tables as they were.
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
// therefore need names of their own. Running it again updates what an
// earlier run copied instead of copying it twice.
func MigrateFromSpatie(ctx context.Context, options SpatieOptions) (SpatieResult, error) {
	run := spatieRun{pbac: From(ctx), options: options}

	return run.run(ctx)
}

type spatieRun struct {
	pbac    *PBAC
	options SpatieOptions
	result  SpatieResult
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
	collapse, err := r.shouldCollapseDirectPermissions(ctx)
	if err != nil || !collapse {
		return err
	}
	r.result.DirectPermissions, err = r.collapseDirectPermissions(ctx)

	return err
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
	ID        int64   `db:"id"`
	Name      string  `db:"name"`
	GuardName *string `db:"guard_name"`
	CreatedAt raw     `db:"created_at"`
	UpdatedAt raw     `db:"updated_at"`
	Team      raw     `db:"team"`
}

// spatieLink is a row of spatie's role_has_permissions, model_has_roles or
// model_has_permissions table.
type spatieLink struct {
	RoleID       int64  `db:"role_id"`
	PermissionID int64  `db:"permission_id"`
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

func (r *spatieRun) migrateRoles(ctx context.Context) (int, error) {
	rows, hasTeam, err := r.sourceRows(ctx, r.options.Source.Roles, true)
	if err != nil {
		return 0, err
	}
	for _, row := range rows {
		unique := db.Values{"name": r.prefix(row.Name, row.GuardName)}
		if r.options.WithTeams {
			var team any
			if hasTeam {
				team = row.Team.value
			}
			unique[r.pbac.config.Columns.OrganisationForeignKey] = team
		}
		if err := r.upsert(ctx, r.pbac.config.Tables.Roles, unique, timestamps(row), true); err != nil {
			return 0, err
		}
	}

	return len(rows), nil
}

func (r *spatieRun) links(ctx context.Context, table string, columns ...string) ([]spatieLink, error) {
	hasTeam, err := r.hasTeamColumn(ctx, table)
	if err != nil {
		return nil, err
	}
	if hasTeam {
		columns = append(columns, r.options.TeamColumn+" as team")
	}

	return db.Table(table).Select(columns...).OrderBy(columns[0]).Get[spatieLink](ctx)
}

func (r *spatieRun) migrateRolePermissions(ctx context.Context) (int, error) {
	links, err := r.links(ctx, r.options.Source.RoleHasPermissions, "role_id", "permission_id")
	if err != nil {
		return 0, err
	}
	columns, count := r.pbac.config.Columns, 0
	for _, link := range links {
		role, permission, err := r.targetRoleAndPermission(ctx, link)
		if err != nil {
			return 0, err
		}
		if role == nil || permission == nil {
			continue
		}
		unique := db.Values{
			columns.RolePivotKey:       role,
			columns.PermissionPivotKey: permission,
			"target_type":              nil,
			columns.TargetMorphKey:     nil,
		}
		if err := r.upsert(ctx, r.pbac.config.Tables.RoleHasPermissions, unique, nil, false); err != nil {
			return 0, err
		}
		count++
	}

	return count, nil
}

func (r *spatieRun) targetRoleAndPermission(ctx context.Context, link spatieLink) (role, permission any, err error) {
	if role, err = r.targetRole(ctx, link.RoleID); err != nil {
		return nil, nil, err
	}
	permission, err = r.targetPermission(ctx, link.PermissionID)

	return role, permission, err
}

func (r *spatieRun) migrateRoleAssignments(ctx context.Context) (int, error) {
	links, err := r.links(ctx, r.options.Source.ModelHasRoles, "role_id", "model_type", "model_id")
	if err != nil {
		return 0, err
	}
	columns, count := r.pbac.config.Columns, 0
	for _, link := range links {
		role, err := r.targetRole(ctx, link.RoleID)
		if err != nil {
			return 0, err
		}
		if role == nil {
			continue
		}
		unique := db.Values{
			columns.RolePivotKey:  role,
			"model_type":          link.ModelType,
			columns.ModelMorphKey: link.ModelID.value,
		}
		if err := r.upsert(ctx, r.pbac.config.Tables.ModelHasRoles, unique, nil, false); err != nil {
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

func (r *spatieRun) collapseDirectPermissions(ctx context.Context) (int, error) {
	links, err := r.links(ctx, r.options.Source.ModelHasPermissions, "model_id", "permission_id", "model_type")
	if err != nil {
		return 0, err
	}
	cfg, count := r.pbac.config, 0
	for _, link := range links {
		permission, err := r.targetPermission(ctx, link.PermissionID)
		if err != nil {
			return 0, err
		}
		if permission == nil {
			continue
		}

		unique := db.Values{"name": fmt.Sprintf("user:%v", link.ModelID.value)}
		if r.options.WithTeams {
			unique[cfg.Columns.OrganisationForeignKey] = link.Team.value
		}
		if err := r.upsert(ctx, cfg.Tables.Roles, unique, db.Values{"created_at": db.Raw("CURRENT_TIMESTAMP"), "updated_at": db.Raw("CURRENT_TIMESTAMP")}, true); err != nil {
			return 0, err
		}
		role, err := matching(db.Table(cfg.Tables.Roles), unique).Value[Key](ctx, "id")
		if err != nil {
			return 0, err
		}

		if err := r.upsert(ctx, cfg.Tables.RoleHasPermissions, db.Values{
			cfg.Columns.RolePivotKey:       role.bind(),
			cfg.Columns.PermissionPivotKey: permission,
			"target_type":                  nil,
			cfg.Columns.TargetMorphKey:     nil,
		}, nil, false); err != nil {
			return 0, err
		}
		if err := r.upsert(ctx, cfg.Tables.ModelHasRoles, db.Values{
			cfg.Columns.RolePivotKey:  role.bind(),
			"model_type":              link.ModelType,
			cfg.Columns.ModelMorphKey: link.ModelID.value,
		}, nil, false); err != nil {
			return 0, err
		}
		count++
	}

	return count, nil
}

// targetRole returns the key of the PBAC role a spatie role was copied to, or
// nil when it wasn't, such as a role of a guard the run left out.
func (r *spatieRun) targetRole(ctx context.Context, id int64) (any, error) {
	rows, hasTeam, err := r.sourceRowByID(ctx, r.options.Source.Roles, id)
	if err != nil || rows == nil {
		return nil, err
	}
	query := db.Table(r.pbac.config.Tables.Roles).WhereEq("name", r.prefix(rows.Name, rows.GuardName))
	if r.options.WithTeams && hasTeam {
		query = matching(query, db.Values{r.pbac.config.Columns.OrganisationForeignKey: rows.Team.value})
	}

	return r.targetKey(ctx, query)
}

// targetPermission returns the key of the PBAC permission a spatie
// permission was copied to, or nil when it wasn't.
func (r *spatieRun) targetPermission(ctx context.Context, id int64) (any, error) {
	row, _, err := r.sourceRowByID(ctx, r.options.Source.Permissions, id)
	if err != nil || row == nil {
		return nil, err
	}

	return r.targetKey(ctx, db.Table(r.pbac.config.Tables.Permissions).WhereEq("name", r.prefix(row.Name, row.GuardName)))
}

func (r *spatieRun) sourceRowByID(ctx context.Context, table string, id int64) (*spatieRow, bool, error) {
	columns := []string{"id", "name", "guard_name"}
	hasTeam, err := r.hasTeamColumn(ctx, table)
	if err != nil {
		return nil, false, err
	}
	if hasTeam {
		columns = append(columns, r.options.TeamColumn+" as team")
	}
	rows, err := db.Table(table).Select(columns...).WhereEq("id", id).Limit(1).Get[spatieRow](ctx)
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
	flags.BoolVar(&c.options.WithTeams, "with-teams", false, "Carry the team over as the role's organisation")
	flags.BoolVar(&c.options.CollapseDirectPermissions, "collapse-direct-permissions", false, `Turn model_has_permissions into per-model roles named "user:<id>"`)
	flags.BoolVar(&c.options.Commit, "commit", false, "Keep the result. Without it, the run is a dry run in a rolled-back transaction")
}

func (c *migrateFromSpatie) Run(ctx context.Context, out *console.Console) error {
	if c.connection != "" {
		ctx = db.Connection(ctx, c.connection)
	}
	if c.options.Commit {
		out.Info("Running migration in COMMIT mode.")
	} else {
		out.Info("Running migration in DRY-RUN mode (use -commit to persist).")
	}

	result, err := MigrateFromSpatie(ctx, c.options)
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
