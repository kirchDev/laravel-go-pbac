package pbac

import (
	"context"
	"flag"

	laravel "go.laravel.com"
	"go.laravel.com/console"
)

// roleCommand is what pbac:role:assign and pbac:role:revoke share: the
// arguments, the scope flags and the output.
type roleCommand struct {
	pbac         *PBAC
	global       bool
	organisation string
	morph        string
}

func (c *roleCommand) Flags(flags *flag.FlagSet) {
	flags.BoolVar(&c.global, "global", false, "Target the global role")
	flags.StringVar(&c.organisation, "organisation", "", "Target the role bound to this `organisation`")
	flags.StringVar(&c.morph, "type", "", "Morph `type` of the model that holds the role (defaults to PBAC_DEFAULT_MORPH)")
}

func (*roleCommand) Arguments() []laravel.Argument {
	return []laravel.Argument{
		{Name: "identifier", Description: "Key of the model that holds the role", Required: true},
		{Name: "role", Description: "Name of the role", Required: true},
	}
}

// assignRole is pbac:role:assign, which assigns a role to a model.
type assignRole struct {
	roleCommand
}

func (*assignRole) Name() string        { return "pbac:role:assign" }
func (*assignRole) Description() string { return "Assign a role to a model" }

func (c *assignRole) Run(ctx context.Context, out *console.Console) error {
	return c.change(ctx, out, c.pbac.assign)
}

// revokeRole is pbac:role:revoke, which takes a role away from a model.
type revokeRole struct {
	roleCommand
}

func (*revokeRole) Name() string        { return "pbac:role:revoke" }
func (*revokeRole) Description() string { return "Revoke a role from a model" }

func (c *revokeRole) Run(ctx context.Context, out *console.Console) error {
	return c.change(ctx, out, c.pbac.remove)
}

func (c *roleCommand) change(
	ctx context.Context,
	out *console.Console,
	apply func(ctx context.Context, actor Target, roles []RoleRef) error,
) error {
	cfg := c.pbac.config
	identifier, name := out.Args[0], out.Args[1]

	ref, ctx, err := c.scope(ctx, name)
	if err != nil {
		return err
	}

	morph := c.morph
	if morph == "" {
		morph = cfg.DefaultMorph
	}
	actor := Target{Type: morph, Key: parseKey(identifier, cfg.Keys.ModelMorph)}

	if err := apply(ctx, actor, []RoleRef{ref}); err != nil {
		return err
	}

	return c.render(ctx, out, actor)
}

// scope returns the role reference the flags name, and the context to
// resolve it in. A scope is never inferred: a forgotten flag must not
// silently grant a global role.
func (c *roleCommand) scope(ctx context.Context, name string) (RoleRef, context.Context, error) {
	enabled := c.pbac.config.OrganisationEnabled
	switch {
	case !enabled && (c.global || c.organisation != ""):
		return nil, ctx, &InvalidScopeError{Reason: "Organisations are disabled (PBAC_ORGANISATION_ENABLED), so -global and -organisation do not apply. Drop the flag."}
	case !enabled:
		return Named(name), ctx, nil
	case c.global && c.organisation != "":
		return nil, ctx, &InvalidScopeError{Reason: "Pass either -global or -organisation=<id>, not both."}
	case c.global:
		return Global(name), ctx, nil
	case c.organisation == "":
		return nil, ctx, &InvalidScopeError{Reason: "A scope is required: pass -global for a global role, or -organisation=<id> for an organisation-bound one."}
	default:
		organisation := parseKey(c.organisation, c.pbac.config.Keys.Organisation)

		return Named(name), WithOrganisation(ctx, organisation), nil
	}
}

// render prints the model's roles as they stand after the change, the
// verification a bootstrap call needs without a separate list command.
func (c *roleCommand) render(ctx context.Context, out *console.Console, actor Target) error {
	roles, err := c.pbac.roleList(ctx, actor)
	if err != nil {
		return err
	}
	if len(roles) == 0 {
		out.Info("No roles assigned.")

		return nil
	}

	if !c.pbac.config.OrganisationEnabled {
		rows := make([][]string, len(roles))
		for i, role := range roles {
			rows[i] = []string{role.Name}
		}
		out.Table([]string{"Role"}, rows)

		return nil
	}

	rows := make([][]string, len(roles))
	for i, role := range roles {
		scope := "global"
		if !role.OrganisationID.IsZero() {
			scope = role.OrganisationID.String()
		}
		rows[i] = []string{role.Name, scope}
	}
	out.Table([]string{"Role", "Scope"}, rows)

	return nil
}
