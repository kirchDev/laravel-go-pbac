package pbac

import (
	"cmp"
	"context"
	"log/slog"
	"slices"
	"strconv"
	"strings"
	"sync"

	"go.laravel.com/auth"
	"go.laravel.com/config"
	"go.laravel.com/db"
)

// Inspect decides whether actor may use ability, for every model or on
// target. actor is a model, such as &user, a *Target, or nil for a guest.
//
// It returns a nil Decision when no permission is named ability and
// [Config.ManageExistingPermissionsOnly] is on, unless an access policy
// denies it first. Access policies run on every check. Role decisions may
// be reused within the unit of work, except inside a database transaction
// or when a candidate depends on inheritance or a [Condition]. Pass a
// record with [TargetOf] so callbacks can use it.
//
// Roles of the active contexts count beside the global ones, see
// [WithContexts]. When target names its contexts, see [HasContexts], a role
// of a context counts only if the record names that context too.
func Inspect[A any](ctx context.Context, actor *A, ability string, target ...Target) (*Decision, error) {
	p := From(ctx)
	return p.inspect(ctx, directActor(actor), nil, ability, first(target), p.authorizationReads(ctx, ability))
}

// Allows reports whether actor may use ability, for every model or on
// target. An ability PBAC doesn't manage is denied.
func Allows[A any](ctx context.Context, actor *A, ability string, target ...Target) (bool, error) {
	decision, err := Inspect(ctx, actor, ability, target...)

	return decision != nil && decision.Allowed(), err
}

// Ability returns an auth.Ability that PBAC decides, for a policy to return:
//
//	func PublishPost(post *models.Post) auth.Ability[models.User] {
//		return pbac.Ability[models.User]("posts.publish", pbac.TargetOf(post))
//	}
//
// PBAC uses the context passed when the returned ability is called.
// A denial carries the reason code as its message. An ability PBAC doesn't
// manage is denied with pbac.permission_not_found; [AbilityOr] lets a rule of
// the application's own decide it instead.
func Ability[U any](ability string, target ...Target) auth.Ability[U] {
	return AbilityOr[U](ability, nil, target...)
}

// AbilityOr returns an auth.Ability that PBAC decides when it manages
// ability, and fallback decides otherwise:
//
//	func UpdatePost(post *models.Post) auth.Ability[models.User] {
//		return pbac.AbilityOr("posts.update", func(_ context.Context, user *models.User) error {
//			return auth.Allow(user.ID == post.UserID)
//		}, pbac.TargetOf(post))
//	}
//
// PBAC and the fallback use the context passed to the returned ability.
// Access policy denials apply even to an ability with no matching permission.
// With [Config.FallbackToPolicies] off or a nil fallback, an ability PBAC
// leaves undecided is denied with pbac.permission_not_found.
func AbilityOr[U any](ability string, fallback auth.Ability[U], target ...Target) auth.Ability[U] {
	return auth.Ability[U](GuestAbilityOr(ability, auth.GuestAbility[U](fallback), target...))
}

// GuestAbility is [Ability] for a check that also runs for guests.
func GuestAbility[U any](ability string, target ...Target) auth.GuestAbility[U] {
	return GuestAbilityOr[U](ability, nil, target...)
}

// GuestAbilityOr is [AbilityOr] for a check that also runs for guests.
// The fallback receives a nil actor when the guest's ability is undecided.
func GuestAbilityOr[U any](ability string, fallback auth.GuestAbility[U], target ...Target) auth.GuestAbility[U] {
	return func(ctx context.Context, user *U) error {
		p := From(ctx)
		actor, resolutionErr := resolveActor(ctx, user)
		decision, err := p.inspect(ctx, actor, resolutionErr, ability, first(target), p.authorizationReads(ctx, ability))
		if err != nil {
			return err
		}
		if decision != nil {
			return decision.Err()
		}
		if fallback != nil && From(ctx).config.FallbackToPolicies {
			return fallback(ctx, user)
		}

		return auth.Deny(ReasonPermissionNotFound)
	}
}

type unredactedKey struct{}

// WithUnredactedTrace returns a context whose decisions keep their trace
// context even where traces are redacted, for a debug route or an admin
// endpoint that shows why a check decided as it did.
func WithUnredactedTrace(ctx context.Context) context.Context {
	return context.WithValue(ctx, unredactedKey{}, true)
}

// TraceRedacted reports whether decisions made in ctx redact their traces:
// never inside [WithUnredactedTrace], else as [Config.RedactTraces] forces,
// else in production unless APP_DEBUG is on.
func TraceRedacted(ctx context.Context) bool {
	if unredacted, _ := ctx.Value(unredactedKey{}).(bool); unredacted {
		return false
	}
	if forced := From(ctx).config.RedactTraces; forced != nil {
		return *forced
	}
	app := config.From(ctx).App

	return app.Env == config.Production && !app.Debug
}

type authorizationReads struct {
	permission func() (*Permission, error)
	policies   func() ([]enabledPolicy, error)
	batch      func() (grantsByTarget, error)
}

func (p *PBAC) authorizationReads(ctx context.Context, ability string) authorizationReads {
	return authorizationReads{
		permission: sync.OnceValues(func() (*Permission, error) { return p.findPermission(ctx, ability) }),
		policies:   sync.OnceValues(func() ([]enabledPolicy, error) { return p.enabledPolicies(ctx) }),
	}
}

func (p *PBAC) inspect(ctx context.Context, actor *Target, actorErr error, ability string, target *Target, reads authorizationReads) (*Decision, error) {
	storage := p.storage(ctx)
	transaction := db.InTransaction(storage)
	s := storeOf(ctx)
	redacted := TraceRedacted(ctx)
	finish := func(decision *Decision, fresh bool) (*Decision, error) {
		if decision != nil {
			decision = decision.withRedaction(redacted)
		}
		if !transaction {
			s.remember(decision)
		}
		if fresh {
			p.log(ctx, actor, ability, decision)
		}

		return decision, nil
	}

	var original any
	if actor != nil {
		original = actor.record
		if original == nil {
			original = actor
		}
	}
	if target != nil {
		target = target.resolveContexts()
	}
	contexts, contextErr := countingContexts(ctx, target)
	switch {
	case actorErr != nil:
		return finish(p.failedDecision(ctx, reads, &Target{}, target, contexts, ReasonActorResolutionFailed, contextErr != nil), true)
	case actor != nil && !p.holderMatches(storage, *actor):
		return finish(p.failedDecision(ctx, reads, original, target, contexts, ReasonConnectionMismatch, contextErr != nil), true)
	case contextErr != nil:
		decision := p.failedDecision(ctx, reads, original, target, contexts, ReasonContextResolutionFailed, true)
		if decision == nil && actor != nil && actor.Type == "" {
			decision = denial(ReasonActorNotModel)
		}

		return finish(decision, true)
	}

	// A batch reuses its reads locally. A transaction can see changes that
	// are still uncommitted, so its decisions never enter the request cache.
	remember := reads.batch == nil && !transaction
	var key lookupKey
	var cached *Decision
	var hit bool
	var revision uint64
	if remember {
		key = lookupKey{db.From(db.Writer(storage)).Pool(), cacheKey(ctx, actor, ability, target)}
		cached, hit, revision = s.decision(key)
	}

	policies, err := reads.policies()
	if err != nil {
		return finish(policyLoadFailed(), true)
	}
	if len(policies) > 0 {
		permission, err := reads.permission()
		if err != nil {
			return finish(policyLoadFailed(), true)
		}
		if decision := p.inspectPolicies(ctx, policies, permission, original, ability, target, contexts); decision != nil {
			return finish(decision, true)
		}
	}
	if hit {
		return finish(cached, false)
	}
	if actor != nil && actor.Type == "" {
		return finish(denial(ReasonActorNotModel), true)
	}

	permission, err := reads.permission()
	if err != nil {
		return nil, err
	}
	decision, dynamic, err := p.decide(ctx, storage, actor, ability, permission, target, contexts, reads.batch)
	if err != nil {
		return nil, err
	}
	if decision != nil {
		decision = decision.withRedaction(redacted)
	}
	if remember && !dynamic {
		s.rememberDecision(key, decision, revision)
	}

	return finish(decision, true)
}

// A failed resolution still lets the application decide an unknown ability
// when PBAC can establish that no all-permissions policy can protect it.
func (p *PBAC) failedDecision(ctx context.Context, reads authorizationReads, actor any, target *Target, counting []Target, reason string, scopeFailed bool) *Decision {
	if p.config.ManageExistingPermissionsOnly {
		permission, permissionErr := reads.permission()
		policies, policyErr := reads.policies()
		if permissionErr == nil && policyErr == nil && permission == nil {
			protected := slices.ContainsFunc(policies, func(entry enabledPolicy) bool {
				matches, _ := entry.matchContext(activeContexts(ctx), target, counting)
				return entry.appliesTo(actor, nil) && (scopeFailed || matches)
			})
			if !protected {
				return nil
			}
		}
	}
	return denial(reason)
}

func denial(reason string) *Decision {
	var trace Trace
	trace.add(strings.TrimPrefix(reason, "pbac."))

	return &Decision{reason: reason, trace: trace}
}

// countingContexts intersects a record's declared contexts with the active
// set. A record with no declaration can use a same-morph active context only
// when the record is that context.
func countingContexts(ctx context.Context, target *Target) ([]Target, error) {
	active := activeContexts(ctx)
	if target == nil {
		return active, nil
	}
	if target.declared == nil {
		if !target.identified() {
			return active, nil
		}
		_, sameType := slices.BinarySearchFunc(active, target.Type, func(c Target, typ string) int {
			return cmp.Compare(c.Type, typ)
		})
		if !sameType {
			return active, nil
		}

		counting := make([]Target, 0, len(active))
		for _, c := range active {
			if c.Type != target.Type || c.identity() == target.identity() {
				counting = append(counting, c)
			}
		}

		return counting, nil
	}
	if target.declared.err != nil {
		return nil, target.declared.err
	}
	counting := make([]Target, 0, len(target.declared.contexts))
	for _, scope := range target.declared.contexts {
		if i, ok := slices.BinarySearchFunc(active, scope, compareTargets); ok {
			counting = append(counting, active[i])
		}
	}
	return counting, nil
}

func (p *PBAC) decide(ctx, storage context.Context, actor *Target, ability string, permission *Permission, target *Target, contexts []Target, batch func() (grantsByTarget, error)) (*Decision, bool, error) {
	var trace Trace
	if permission == nil {
		trace.add("permission_not_managed", Field{"ability", ability})
		if p.config.ManageExistingPermissionsOnly {
			return nil, false, nil
		}

		return &Decision{reason: ReasonPermissionNotFound, trace: trace}, false, nil
	}

	var role *roleAssignment
	var dynamic bool
	if actor != nil {
		var grants grantsByTarget
		var err error
		if batch != nil {
			grants, err = batch()
		} else {
			var rows []roleAssignment
			rows, dynamic, err = p.grantsFor(storage, *actor, *permission, contexts, false, target, true)
			dynamic = dynamic || slices.ContainsFunc(rows, func(row roleAssignment) bool { return row.Condition != nil })
			grants = indexGrants(rows)
		}
		if err != nil {
			return nil, dynamic, err
		}
		if actor.record == nil {
			copied := *actor
			copied.record = actor
			actor = &copied
		}
		role = p.grantingRole(ctx, grants, *actor, *permission, target, contexts)
	}
	if role != nil {
		// The context says where the access came from; both fields are empty
		// for a global role.
		fields := []Field{
			{"role_id", role.ID.String()},
			{"role", role.Name},
			{"context_type", role.ContextType},
			{"context_id", role.ContextID},
			{"holder_type", role.HolderType},
			{"holder_id", role.HolderKey.String()},
		}
		if role.Condition != nil {
			fields = append(fields, Field{"condition", *role.Condition})
		}
		trace.add("role_permission_grant", fields...)
	}
	trace.add("role_permission_query", Field{"allowed", role != nil}, Field{"targeted", target != nil && target.identified()})

	if role != nil {
		trace.add("role_permission_allowed")

		return &Decision{allowed: true, reason: ReasonRolePermissionAllowed, trace: trace}, dynamic, nil
	}
	trace.add("no_matching_role_permission")

	return &Decision{reason: ReasonNoMatchingRolePermission, trace: trace}, dynamic, nil
}

// cacheKey is everything a decision depends on. The active contexts are part
// of it, so a decision made in one set of contexts is never reused in
// another, and so is what the record says about its contexts: a record that
// names none is not one that says nothing.
func cacheKey(ctx context.Context, actor *Target, ability string, target *Target) string {
	var key strings.Builder
	// Each part carries its length, so no value can run into the next one.
	part := func(s string) {
		key.WriteString(strconv.Itoa(len(s)))
		key.WriteByte(':')
		key.WriteString(s)
	}
	set := func(contexts []Target) {
		key.WriteString(strconv.Itoa(len(contexts)))
		key.WriteByte('[')
		for _, c := range contexts {
			part(c.Type)
			part(c.Key.String())
		}
		key.WriteByte(']')
	}

	if actor == nil {
		key.WriteByte('-')
	} else {
		part(actor.Type)
		part(actor.Key.String())
		part(strconv.FormatBool(actor.identified()))
	}
	part(ability)
	set(activeContexts(ctx))
	switch {
	case target == nil:
		key.WriteByte('-')
	case target.declared == nil:
		part(target.Type)
		part(target.Key.String())
		part(strconv.FormatBool(target.identified()))
		key.WriteByte('*')
	default:
		part(target.Type)
		part(target.Key.String())
		part(strconv.FormatBool(target.identified()))
		set(target.declared.contexts)
	}

	return key.String()
}

// log writes a fresh decision to the application's log when the settings ask
// for it.
func (p *PBAC) log(ctx context.Context, actor *Target, ability string, decision *Decision) {
	cfg := p.config
	if decision == nil || !cfg.LogDecisions || cfg.LogOn == LogDenials && decision.Allowed() {
		return
	}

	active := activeContexts(ctx)
	contexts := make([]string, len(active))
	for i, c := range active {
		contexts[i] = c.String()
	}
	subject := "guest"
	if actor != nil {
		subject = actor.String()
	}
	slog.Default().Log(ctx, cfg.LogLevel, "pbac.decision",
		"allowed", decision.Allowed(),
		"reason", decision.Reason(),
		"ability", ability,
		"actor", subject,
		"contexts", contexts,
		"trace", decision.Trace().Formatted(),
	)
}
