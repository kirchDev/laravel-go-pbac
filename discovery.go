package pbac

import (
	"cmp"
	"context"
	"slices"
	"sync"

	"go.laravel.com/db"
)

// InspectMany inspects the targets in order and preserves nil decisions for
// abilities PBAC leaves to the application. It resolves a login once and
// shares permission, policy and grant reads across the batch. Policies and
// grant conditions run for each applicable record.
func InspectMany[A any](ctx context.Context, login *A, ability string, targets []Target) ([]*Decision, error) {
	decisions := make([]*Decision, len(targets))
	if len(targets) == 0 {
		return decisions, nil
	}
	p := From(ctx)
	actor, resolutionErr := resolveActor(ctx, login)
	reads := p.authorizationReads(ctx, ability)
	reads.batch = sync.OnceValues(func() (grantsByTarget, error) {
		permission, err := reads.permission()
		if err != nil || actor == nil || permission == nil {
			return grantsByTarget{}, err
		}
		rows, _, err := p.grantsFor(db.Writer(p.storage(ctx)), *actor, *permission, activeContexts(ctx), false, nil, false)

		return indexGrants(rows), err
	})
	for i := range targets {
		decision, err := p.inspect(ctx, actor, resolutionErr, ability, &targets[i], reads)
		if err != nil {
			return nil, err
		}
		decisions[i] = decision
	}

	return decisions, nil
}

// Candidates describe where access might come from before individual
// records are inspected. An enabled applicable policy can widen the set.
type Candidates struct {
	Managed            bool
	Global             bool
	Contexts           []Target
	Targets            []TargetCandidate
	RequiresInspection bool
}

// TargetCandidate is one target and the optional context of its grant.
// The same target may have candidates from multiple contexts.
type TargetCandidate struct {
	Target  Target
	Context *Target
}

// PermissionCandidates discovers possible access across all scopes for the
// login. contextType selects the morph type returned in [Candidates.Contexts].
// Use [InspectMany] with the appropriate active contexts to authorize records.
func PermissionCandidates[A any](ctx context.Context, login *A, ability, contextType string) (Candidates, error) {
	p := From(ctx)
	actor, err := resolveActor(ctx, login)
	if err != nil {
		return Candidates{}, err
	}
	ctx = db.Writer(p.storage(ctx))
	permission, err := p.findPermission(ctx, ability)
	if err != nil {
		return Candidates{}, err
	}
	if permission == nil {
		managed := !p.config.ManageExistingPermissionsOnly
		return Candidates{Managed: managed, RequiresInspection: !managed}, nil
	}

	result := Candidates{Managed: true}
	var original any
	contexts := make(map[morphIdentity]Target)
	if actor != nil {
		if !p.holderMatches(ctx, *actor) {
			return result, nil
		}
		original = actor
		rows, _, err := p.grantsFor(ctx, *actor, *permission, nil, true, nil, false)
		if err != nil {
			return Candidates{}, err
		}
		type scopedTarget struct{ target, scope morphIdentity }
		seen := make(map[scopedTarget]bool)
		for _, row := range rows {
			result.RequiresInspection = result.RequiresInspection || row.Condition != nil
			scope, contextual := row.Place().Context()
			switch {
			case row.TargetType != nil:
				target := Target{Type: *row.TargetType, Key: row.TargetKey}
				key := scopedTarget{target.identity(), scope.identity()}
				if !seen[key] {
					candidate := TargetCandidate{Target: target}
					if contextual {
						candidate.Context = &scope
					}
					result.Targets = append(result.Targets, candidate)
					seen[key] = true
				}
			case !contextual:
				result.Global = true
			case scope.Type == contextType:
				contexts[scope.identity()] = scope
			}
		}
	}

	policies, err := p.enabledPolicies(ctx)
	if err != nil {
		return Candidates{}, err
	}
	for _, entry := range policies {
		if !entry.appliesTo(original, permission) {
			continue
		}
		result.RequiresInspection = true
		if entry.ContextType == nil && entry.ContextID == nil {
			result.Global = true
		} else if entry.ContextType != nil && entry.ContextID != nil && *entry.ContextType == contextType {
			scope := Target{Type: *entry.ContextType, Key: TextKey(*entry.ContextID)}
			contexts[scope.identity()] = scope
		}
	}
	result.Contexts = sortedContexts(contexts)
	slices.SortFunc(result.Targets, func(a, b TargetCandidate) int {
		return cmp.Or(compareTargets(a.Target, b.Target), compareTargets(deref(a.Context), deref(b.Context)))
	})

	return result, nil
}

// RoleContexts lists the contexts of contextType where the login holds or
// inherits at least one role, independently of the active contexts.
func RoleContexts[A any](ctx context.Context, login *A, contextType string) ([]Target, error) {
	p := From(ctx)
	actor, err := resolveActor(ctx, login)
	if err != nil {
		return nil, err
	}
	ctx = db.Writer(p.storage(ctx))
	if actor == nil || !p.usableHolder(ctx, *actor) {
		return []Target{}, nil
	}
	query := p.effectiveRoles(*actor, true).
		WhereEq("roles.context_type", contextType).
		WhereRaw(exactText(db.From(ctx).Dialect(), "roles.context_type")+" = ?", contextType).
		WhereNotNull("roles.context_id")
	rows, err := selectAssignments(ctx, query)
	if err != nil {
		return nil, err
	}
	rows, _, err = p.liveAssignments(ctx, rows)
	if err != nil {
		return nil, err
	}
	contexts := make(map[morphIdentity]Target)
	for _, row := range rows {
		if scope, ok := row.Place().Context(); ok {
			contexts[scope.identity()] = scope
		}
	}

	return sortedContexts(contexts), nil
}

func sortedContexts(contexts map[morphIdentity]Target) []Target {
	result := make([]Target, 0, len(contexts))
	for _, scope := range contexts {
		result = append(result, scope)
	}
	slices.SortFunc(result, compareTargets)

	return result
}
