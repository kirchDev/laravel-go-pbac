package pbac

import (
	"context"
	"flag"
	"fmt"

	"go.laravel.com/console"
	"go.laravel.com/db"
)

type policyCommand struct {
	pbac    *PBAC
	actions []policyAction
	force   bool
}

type policyAction struct {
	name string
	id   string
}

func (*policyCommand) Name() string { return "pbac:policy" }
func (*policyCommand) Description() string {
	return "List, enable, disable or delete stored access policies"
}

func (c *policyCommand) Flags(flags *flag.FlagSet) {
	for _, name := range []string{"enable", "disable", "delete"} {
		flags.Func(name, "Select a stored policy entry by `ID`", func(id string) error {
			c.actions = append(c.actions, policyAction{name: name, id: id})

			return nil
		})
	}
	flags.BoolVar(&c.force, "force", false, "Delete without asking for confirmation")
}

func (c *policyCommand) Run(ctx context.Context, out *console.Console) error {
	switch len(c.actions) {
	case 0:
		return c.list(ctx, out)
	case 1:
	default:
		return &InvalidPolicyEntryError{Reason: "Choose only one of --enable, --disable or --delete."}
	}

	action := c.actions[0]
	id, err := c.pbac.policyID(action.id)
	if err != nil {
		return err
	}
	var message string
	switch action.name {
	case "delete":
		if !c.force {
			confirmed, err := out.Confirm(ctx, fmt.Sprintf("Delete policy entry [%s]?", id), false)
			if err != nil {
				return err
			}
			if !confirmed {
				return &InvalidPolicyEntryError{Reason: "Deletion requires confirmation or --force."}
			}
		}
		message, err = "Deleted", DeletePolicyEntry(ctx, id)
	case "enable":
		message, err = "Enabled", SetPolicyEntryEnabled(ctx, id, true)
	case "disable":
		message, err = "Disabled", SetPolicyEntryEnabled(ctx, id, false)
	}
	if err != nil {
		return err
	}
	out.Info(fmt.Sprintf("%s policy entry [%s].", message, id))

	return nil
}

func (c *policyCommand) list(ctx context.Context, out *console.Console) error {
	entries, err := db.Table(c.pbac.config.Tables.Policies).On(db.Writer(ctx)).OrderBy("id").Get[policyRow](ctx)
	if err != nil {
		return err
	}
	rows := make([][]string, 0, len(entries))
	for _, entry := range entries {
		scope := "Global"
		if entry.ContextType != nil {
			scope = *entry.ContextType + ":" + deref(entry.ContextID)
		}
		enabled := "No"
		if entry.Enabled {
			enabled = "Yes"
		}
		rows = append(rows, []string{entry.ID.String(), entry.Name, string(entry.Audience), scope, enabled})
	}
	out.Table([]string{"ID", "Name", "Audience", "Context", "Enabled"}, rows)

	return nil
}
