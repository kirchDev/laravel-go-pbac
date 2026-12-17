package pbac

import (
	"context"
	"flag"

	laravel "go.laravel.com"
	"go.laravel.com/console"
	"go.laravel.com/db"
)

// roleCommand is what pbac:role:assign and pbac:role:revoke share: the
// arguments, the flags that name the place and the output.
type roleCommand struct {
	pbac        *PBAC
	global      bool
	contextType string
	contextID   string
	morph       string
	onlyFor     *string
}

func (c *roleCommand) Flags(flags *flag.FlagSet) {
	flags.BoolVar(&c.global, "global", false, "Use the global role")
	flags.StringVar(&c.contextType, "context-type", "", "Morph `type` of the context the role belongs to")
	flags.StringVar(&c.contextID, "context-id", "", "`key` of the context the role belongs to")
	flags.StringVar(&c.morph, "type", "", "Morph `type` of the model that holds the role (defaults to PBAC_DEFAULT_MORPH)")
	flags.Func("only-for-role", "Limit inheritance to members with this `role` of the holder", func(name string) error {
		c.onlyFor = &name

		return nil
	})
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
	return c.change(ctx, out, (*PBAC).assign)
}

// revokeRole is pbac:role:revoke, which takes a role away from a model.
type revokeRole struct {
	roleCommand
}

func (*revokeRole) Name() string        { return "pbac:role:revoke" }
func (*revokeRole) Description() string { return "Revoke a role from a model" }

func (c *revokeRole) Run(ctx context.Context, out *console.Console) error {
	return c.change(ctx, out, (*PBAC).remove)
}

func (c *roleCommand) change(
	ctx context.Context,
	out *console.Console,
	apply func(p *PBAC, ctx context.Context, place Place, actor Target, keys []assignmentKey) error,
) error {
	cfg := c.pbac.config
	identifier, name := out.Args[0], out.Args[1]

	place, err := c.place()
	if err != nil {
		return err
	}

	morph := c.morph
	if morph == "" {
		morph = cfg.DefaultMorph
	}
	actor := Target{Type: morph, Key: TextKey(identifier)}

	role := Named(name)
	if c.onlyFor != nil {
		role = OnlyForRole(role, Named(*c.onlyFor))
	}
	if err := changeRoles(ctx, &place, actor, []RoleRef{role}, apply); err != nil {
		return err
	}

	return c.render(ctx, out, actor)
}

// place returns the place the flags name. It is never inferred: a forgotten
// flag must not silently use a global role.
func (c *roleCommand) place() (Place, error) {
	context := c.contextType != "" && c.contextID != ""
	if c.global == context || !context && (c.contextType != "" || c.contextID != "") {
		return Place{}, &InvalidScopeError{Reason: "Pass --global or both --context-type and --context-id."}
	}
	if c.global {
		return Global(), nil
	}

	return In(&Target{Type: c.contextType, Key: TextKey(c.contextID)}), nil
}

// render prints the model's roles as they stand after the change, the
// verification a bootstrap call needs without a separate list command.
func (c *roleCommand) render(ctx context.Context, out *console.Console, actor Target) error {
	roles, err := c.pbac.roleList(db.Writer(c.pbac.storage(ctx)), actor)
	if err != nil {
		return err
	}
	if len(roles) == 0 {
		out.Info("No roles assigned.")

		return nil
	}

	rows := make([][]string, len(roles))
	for i, role := range roles {
		rows[i] = []string{role.Name, role.Place().String()}
	}
	out.Table([]string{"Role", "Scope"}, rows)

	return nil
}
