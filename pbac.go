// Package pbac is policy-based access control for Laravel for Go
// applications, with roles, permissions, roles that belong to a context such
// as a team, and decision traces.
//
// Install it in bootstrap/app.go:
//
//	Packages: []laravel.Package{pbac.New()},
//
// The tables are the ones the PHP package kirchdev/laravel-pbac creates.
package pbac

import (
	"context"
	"maps"

	laravel "go.laravel.com"

	"github.com/kirchDev/laravel-go-pbac/migrations"
)

// PBAC is the package. Install it with laravel.Options.Packages; it is also
// the service that [From] returns.
type PBAC struct {
	configure []func(cfg *Config)
	config    Config
}

// New returns the package. Each configure function changes the settings that
// the package read from the environment.
func New(configure ...func(cfg *Config)) *PBAC {
	return &PBAC{configure: configure}
}

// Register installs the package in an application: its settings, its
// service, its migrations and its console commands. It refuses to start the
// application when a setting can't work.
func (p *PBAC) Register(app *laravel.Registrar) error {
	cfg := configFromEnv(app.Env())
	for _, change := range p.configure {
		change(&cfg)
	}
	if err := cfg.validate(); err != nil {
		return err
	}
	cfg.Policies = maps.Clone(cfg.Policies)
	cfg.Conditions = maps.Clone(cfg.Conditions)
	p.config = cfg

	app.Services(p)
	app.Migrations(migrations.For(cfg.Schema)...)
	app.Commands(&assignRole{pbac: p}, &revokeRole{pbac: p}, &policyCommand{pbac: p})
	if cfg.SpatieMigrationCommand {
		app.Commands(&migrateFromSpatie{pbac: p})
	}

	return nil
}

// From returns the PBAC that ctx's application installed. It panics when the
// application didn't install the package.
func From(ctx context.Context) *PBAC {
	return laravel.ServicesOf[*PBAC](ctx)
}

// Config returns the settings the package runs with.
func (p *PBAC) Config() Config {
	cfg := p.config
	cfg.Policies = maps.Clone(cfg.Policies)
	cfg.Conditions = maps.Clone(cfg.Conditions)

	return cfg
}

// Schema returns the table names, column names and key types the migrations
// and queries use.
func (p *PBAC) Schema() migrations.Schema {
	return p.config.Schema
}
