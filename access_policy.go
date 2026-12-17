package pbac

import (
	"context"
	"slices"

	"go.laravel.com/db"
)

// AccessPolicy evaluates an ability for the original actor and model record.
// A guest has a nil actor. A check with no record or only a type and key has
// a nil model record.
// The active contexts are passed as a snapshot in the order of [Contexts].
// An error or panic denies the ability.
type AccessPolicy func(ctx context.Context, actor any, ability string, contexts []Target, record any) (PolicyResult, error)

// PolicyResult is an access policy's answer to a check.
type PolicyResult uint8

const (
	// PolicyAbstain leaves the decision to other access policies and roles.
	PolicyAbstain PolicyResult = iota
	// PolicyAllow grants a stored permission when the entry applies to the record.
	PolicyAllow
	// PolicyDeny denies the ability even when another rule would allow it.
	PolicyDeny
)

// PolicyAudience selects the actors a stored access policy applies to.
type PolicyAudience string

const (
	// PolicyUsers applies to checks with a non-nil actor.
	PolicyUsers PolicyAudience = "users"
	// PolicyGuests applies to checks with a nil actor.
	PolicyGuests PolicyAudience = "guests"
	// PolicyAll applies to users and guests.
	PolicyAll PolicyAudience = "all"
)

type policyRow struct {
	ID             Key            `db:"id"`
	Name           string         `db:"name"`
	Audience       PolicyAudience `db:"applies_to"`
	AllPermissions bool           `db:"all_permissions"`
	Enabled        bool           `db:"enabled"`
	ContextType    *string        `db:"context_type"`
	ContextID      *string        `db:"context_id"`
}

type enabledPolicy struct {
	policyRow
	permissions map[string]bool
}

type policyLoad struct {
	done    chan struct{}
	entries []enabledPolicy
	err     error
}

func (p *PBAC) enabledPolicies(ctx context.Context) ([]enabledPolicy, error) {
	ctx = p.storage(ctx)
	if db.InTransaction(ctx) {
		return p.loadEnabledPolicies(ctx)
	}

	s := storeOf(ctx)
	connection := db.From(db.Writer(ctx)).Pool()
	s.mu.Lock()
	if load, ok := s.policies[connection]; ok {
		s.mu.Unlock()
		select {
		case <-load.done:
			return load.entries, load.err
		case <-ctx.Done():
			return nil, ctx.Err()
		}
	}
	load := &policyLoad{done: make(chan struct{})}
	s.policies[connection] = load
	s.mu.Unlock()

	load.entries, load.err = p.loadEnabledPolicies(ctx)
	s.mu.Lock()
	defer s.mu.Unlock()
	if load.err != nil && s.policies[connection] == load {
		delete(s.policies, connection)
	}
	close(load.done)

	return load.entries, load.err
}

func (p *PBAC) loadEnabledPolicies(ctx context.Context) ([]enabledPolicy, error) {
	type row struct {
		policyRow
		Permission Key `db:"permission_key"`
	}

	s := p.config.Schema
	rows, err := db.Table(s.Tables.Policies+" as p").
		LeftJoin(s.Tables.PolicyHasPermissions+" as link", "link."+s.PolicyPivotKey(), "=", "p.id").
		WhereEq("p.enabled", true).OrderBy("p.id").
		Select("p.id", "p.name", "p.applies_to", "p.all_permissions", "p.context_type", "p.context_id",
			"link."+s.Columns.PermissionPivotKey+" as permission_key").
		Get[row](db.Writer(ctx))
	if err != nil {
		return nil, err
	}

	var entries []enabledPolicy
	for _, row := range rows {
		if len(entries) == 0 || entries[len(entries)-1].ID != row.ID {
			entries = append(entries, enabledPolicy{policyRow: row.policyRow, permissions: make(map[string]bool)})
		}
		if !row.Permission.IsZero() {
			entries[len(entries)-1].permissions[row.Permission.String()] = true
		}
	}

	return entries, nil
}

func (entry enabledPolicy) appliesTo(actor any, permission *Permission) bool {
	audience := PolicyUsers
	if actor == nil {
		audience = PolicyGuests
	}

	return (entry.Audience == PolicyAll || entry.Audience == audience) &&
		(entry.AllPermissions || permission != nil && entry.permissions[permission.ID.String()])
}

func (p *PBAC) inspectPolicies(ctx context.Context, entries []enabledPolicy, permission *Permission, actor any, ability string, target *Target, counting []Target) *Decision {
	var record any
	if target != nil {
		record = target.record
	}

	var allowed *enabledPolicy
	for i := range entries {
		entry := &entries[i]
		if !entry.appliesTo(actor, permission) {
			continue
		}
		matches, canAllow := entry.matchContext(activeContexts(ctx), target, counting)
		if !matches {
			continue
		}
		switch runAccessPolicy(p.registeredPolicy(entry.Name), ctx, actor, ability, record) {
		case PolicyDeny:
			return entry.decision(false)
		case PolicyAllow:
			if allowed == nil && permission != nil && canAllow {
				allowed = entry
			}
		}
	}
	if allowed != nil {
		return allowed.decision(true)
	}

	return nil
}

func (p *PBAC) registeredPolicy(name string) AccessPolicy {
	if name == "" {
		return nil
	}

	return p.config.Policies[name]
}

// matchContext reports whether a policy can deny and whether it can also
// allow. An allowance needs the context to be active and compatible with the
// record. A denial can protect a record that names or is the context even
// when the caller has activated a different context.
func (entry enabledPolicy) matchContext(active []Target, record *Target, counting []Target) (matches, canAllow bool) {
	if entry.ContextType == nil && entry.ContextID == nil {
		return true, true
	}
	if entry.ContextType == nil || entry.ContextID == nil {
		return false, false
	}

	same := func(candidate Target) bool {
		return candidate.Type == *entry.ContextType && candidate.Key.String() == *entry.ContextID
	}
	activeHere := slices.ContainsFunc(active, same)
	recordIsContext := record != nil && record.identified() && same(*record)
	if record != nil && record.declared != nil {
		named := slices.ContainsFunc(record.declared.contexts, same)

		return activeHere || named || recordIsContext, slices.ContainsFunc(counting, same)
	}

	return activeHere || recordIsContext, activeHere && (record == nil || !record.identified() || record.Type != *entry.ContextType || recordIsContext)
}

func runAccessPolicy(policy AccessPolicy, ctx context.Context, actor any, ability string, record any) (result PolicyResult) {
	result = PolicyDeny
	if policy == nil {
		return result
	}
	defer func() {
		_ = recover()
	}()
	answer, err := policy(ctx, actor, ability, Contexts(ctx), record)
	if err != nil || answer > PolicyDeny {
		return PolicyDeny
	}

	return answer
}

func policyLoadFailed() *Decision {
	var trace Trace
	trace.add("policy_load_failed")

	return &Decision{reason: ReasonPolicyDenied, trace: trace}
}

func (entry enabledPolicy) decision(allowed bool) *Decision {
	reason, step := ReasonPolicyDenied, "policy_denied"
	if allowed {
		reason, step = ReasonPolicyAllowed, "policy_allowed"
	}
	id, _ := entry.ID.Value()
	var contextType, contextID any
	if entry.ContextType != nil {
		contextType, contextID = *entry.ContextType, *entry.ContextID
	}
	var trace Trace
	trace.add(step, Field{"id", id}, Field{"name", entry.Name}, Field{"context_type", contextType},
		Field{"context_id", contextID})

	return &Decision{allowed: allowed, reason: reason, trace: trace}
}
