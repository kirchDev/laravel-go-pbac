package pbac

import "context"

// Condition decides whether a role grant applies. It receives the original
// actor and record, the permission, and all active contexts. Returning false,
// returning an error or panicking makes the grant inapplicable.
type Condition func(ctx context.Context, actor any, permission Permission, contexts []Target, record any) (bool, error)

func (p *PBAC) conditionAllows(ctx context.Context, name string, actor any, permission Permission, target *Target) (allowed bool) {
	condition := p.config.Conditions[name]
	if condition == nil || target == nil || target.record == nil {
		return false
	}

	defer func() {
		if recover() != nil {
			allowed = false
		}
	}()
	ok, err := condition(ctx, actor, permission, Contexts(ctx), target.record)

	return ok && err == nil
}
