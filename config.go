package pbac

import (
	"fmt"
	"log/slog"

	"go.laravel.com/config"

	"github.com/kirchDev/laravel-go-pbac/migrations"
)

// Config is the package's settings. The environment variables set the
// switches; an application changes the rest in a function it passes to [New]:
//
//	pbac.New(func(cfg *pbac.Config) {
//		cfg.Keys.ModelMorph = pbac.KeyUUID
//		cfg.Tables.Roles = "pbac_roles"
//	})
//
// Table names, column names and key types shape the migrations, so set them
// before migrating.
type Config struct {
	// Schema holds the table names, column names and key types, and Upgrade,
	// which only the migration of a database that had organisation roles
	// reads.
	migrations.Schema

	// Connection selects a named Laravel database for PBAC storage. An empty
	// name uses the connection selected by the caller's context.
	Connection string
	// InheritanceHolders lists registered morph names whose live rows can
	// pass their contextual roles on to direct members.
	InheritanceHolders []string

	// Policies registers application access policies by their stored names.
	Policies map[string]AccessPolicy
	// Conditions registers the callbacks that named role grants can use.
	Conditions map[string]Condition

	// ManageExistingPermissionsOnly leaves an ability that no permission row
	// names undecided unless an access policy denies it. The application's
	// own rule can decide an undecided ability. PBAC_MANAGE_EXISTING_PERMISSIONS_ONLY
	// sets it, and it is on unless set.
	ManageExistingPermissionsOnly bool
	// FallbackToPolicies lets [AbilityOr] run the application's own rule for
	// an ability PBAC leaves undecided. Turned off, such an ability is denied
	// with pbac.permission_not_found instead. PBAC_FALLBACK_TO_POLICIES sets
	// it, and it is on unless set.
	FallbackToPolicies bool
	// RedactTraces forces decision traces to drop their context (true) or
	// keep it (false). Left nil, traces are redacted when APP_ENV is
	// production and APP_DEBUG is off. PBAC_TRACE_REDACT sets it.
	RedactTraces *bool
	// LogDecisions writes each fresh decision to the application's log.
	// PBAC_TRACE_LOG sets it, and it is off unless set.
	LogDecisions bool
	// LogOn picks which decisions the log receives. PBAC_TRACE_LOG_ON sets it
	// to deny (the default) or all.
	LogOn LogOn
	// LogLevel is the level decisions are logged at. PBAC_TRACE_LOG_LEVEL
	// sets it, and it is info unless set.
	LogLevel slog.Level
	// DefaultMorph is the morph type the console commands assume when -type
	// is left out. PBAC_DEFAULT_MORPH sets it, and it is user unless set.
	DefaultMorph string
	// SpatieMigrationCommand registers pbac:migrate-from-spatie. Turn it on
	// for the deployment that migrates, then off again.
	// PBAC_ENABLE_SPATIE_MIGRATION_COMMAND sets it, and it is off unless set.
	SpatieMigrationCommand bool
}

// LogOn picks which decisions are logged.
type LogOn string

const (
	// LogDenials logs denials only.
	LogDenials LogOn = "deny"
	// LogAll logs every decision.
	LogAll LogOn = "all"
)

func parseLogOn(value string) (LogOn, error) {
	switch on := LogOn(value); on {
	case LogDenials, LogAll:
		return on, nil
	default:
		return "", fmt.Errorf("expected deny or all, found %q", value)
	}
}

func parseLevel(value string) (slog.Level, error) {
	var level slog.Level
	err := level.UnmarshalText([]byte(value))

	return level, err
}

// configFromEnv reads the settings from env, with the default schema.
func configFromEnv(env *config.Env) Config {
	cfg := Config{
		Schema:                        migrations.DefaultSchema(),
		Connection:                    env.String("PBAC_CONNECTION", ""),
		ManageExistingPermissionsOnly: env.Bool("PBAC_MANAGE_EXISTING_PERMISSIONS_ONLY", true),
		FallbackToPolicies:            env.Bool("PBAC_FALLBACK_TO_POLICIES", true),
		LogDecisions:                  env.Bool("PBAC_TRACE_LOG", false),
		LogOn:                         env.Value("PBAC_TRACE_LOG_ON", LogDenials, parseLogOn),
		LogLevel:                      env.Value("PBAC_TRACE_LOG_LEVEL", slog.LevelInfo, parseLevel),
		DefaultMorph:                  env.String("PBAC_DEFAULT_MORPH", "user"),
		SpatieMigrationCommand:        env.Bool("PBAC_ENABLE_SPATIE_MIGRATION_COMMAND", false),
	}
	if _, ok := env.Lookup("PBAC_TRACE_REDACT"); ok {
		redact := env.Bool("PBAC_TRACE_REDACT", false)
		cfg.RedactTraces = &redact
	}

	return cfg
}

// validate rejects settings the migrations or the queries can't use, so a
// bad one stops the deploy instead of failing the first request.
func (cfg *Config) validate() error {
	for name, condition := range cfg.Conditions {
		if name == "" || condition == nil {
			return &ConfigError{Setting: "Conditions", Reason: fmt.Sprintf("condition %q needs a non-empty name and a callback", name)}
		}
	}

	for _, identifier := range cfg.identifiers() {
		if !validIdentifier(identifier.value) {
			return &ConfigError{
				Setting: identifier.setting,
				Reason:  fmt.Sprintf("%q must be a non-empty name of letters, digits and underscores", identifier.value),
			}
		}
	}

	tables := map[string]bool{}
	for _, identifier := range cfg.identifiers()[:tableCount] {
		tables[identifier.value] = true
	}
	if len(tables) < tableCount {
		return &ConfigError{Setting: "Tables", Reason: "every table needs a name of its own"}
	}

	for setting, kind := range map[string]KeyType{
		"Keys.Primary":     cfg.Keys.Primary,
		"Keys.ModelMorph":  cfg.Keys.ModelMorph,
		"Keys.TargetMorph": cfg.Keys.TargetMorph,
	} {
		if !kind.Valid() {
			return &ConfigError{Setting: setting, Reason: fmt.Sprintf("%q is not one of id, uuid and ulid", kind)}
		}
	}

	if _, err := parseLogOn(string(cfg.LogOn)); err != nil {
		return &ConfigError{Setting: "LogOn", Reason: err.Error()}
	}
	if cfg.DefaultMorph == "" {
		return &ConfigError{Setting: "DefaultMorph", Reason: "the console commands need a morph type to assume"}
	}

	return nil
}

type identifier struct {
	setting string
	value   string
}

// tableCount is the number of tables, which [Config.identifiers] lists first.
const tableCount = 7

// identifiers lists every configured table and column name, tables first,
// each with the setting it comes from.
func (cfg *Config) identifiers() []identifier {
	return []identifier{
		{"Tables.Roles", cfg.Tables.Roles},
		{"Tables.Permissions", cfg.Tables.Permissions},
		{"Tables.RoleHasPermissions", cfg.Tables.RoleHasPermissions},
		{"Tables.ModelHasRoles", cfg.Tables.ModelHasRoles},
		{"Tables.Policies", cfg.Tables.Policies},
		{"Tables.PolicyHasPermissions", cfg.Tables.PolicyHasPermissions},
		{"Tables.AssignmentLocks", cfg.Tables.AssignmentLocks},
		{"Columns.RolePivotKey", cfg.Columns.RolePivotKey},
		{"Columns.PermissionPivotKey", cfg.Columns.PermissionPivotKey},
		{"Columns.ModelMorphKey", cfg.Columns.ModelMorphKey},
		{"Columns.TargetMorphKey", cfg.Columns.TargetMorphKey},
		{"Upgrade.OrganisationColumn", cfg.Upgrade.OrganisationColumn},
	}
}

// validIdentifier reports whether name can be used as a table or column name
// in the raw SQL the migrations and queries build, without quoting surprises.
func validIdentifier(name string) bool {
	if name == "" {
		return false
	}
	for _, c := range name {
		if (c < 'a' || c > 'z') && (c < 'A' || c > 'Z') && (c < '0' || c > '9') && c != '_' {
			return false
		}
	}

	return true
}
