package pbac

import (
	"context"
	"log/slog"
	"slices"
	"strconv"
	"strings"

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
	if actor == nil {
		return p.inspect(ctx, nil, nil, ability, first(target))
	}
	identity := actorOf(actor)
	identity.record = actor

	return p.inspect(ctx, actor, &identity, ability, first(target))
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
		decision, err := Inspect(ctx, user, ability, target...)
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

func (p *PBAC) inspect(ctx context.Context, original any, actor *Target, ability string, target *Target) (*Decision, error) {
	s := storeOf(ctx)
	redacted := TraceRedacted(ctx)
	finish := func(decision *Decision) {
		s.remember(decision)
		p.log(ctx, actor, ability, decision)
	}
	contexts, err := countingContexts(ctx, target)
	if err != nil {
		decision := policyLoadFailed().withRedaction(redacted)
		finish(decision)

		return decision, nil
	}
	if decision := p.inspectPolicies(ctx, original, ability, target, contexts); decision != nil {
		decision = decision.withRedaction(redacted)
		finish(decision)

		return decision, nil
	}

	// Inside a transaction a remembered decision may predate a write the
	// transaction has made, and a fresh one may rest on a write it is about to
	// undo, so nothing is answered from memory and nothing is remembered.
	remember := !db.InTransaction(ctx)
	var key lookupKey
	var revision uint64
	if remember {
		key = lookupKey{db.From(ctx).Pool(), cacheKey(ctx, actor, ability, target)}
		decision, ok, readAt := s.decision(key)
		if ok {
			if decision != nil {
				decision = decision.withRedaction(redacted)
			}
			s.remember(decision)

			return decision, nil
		}
		revision = readAt
	}

	decision, dynamic, err := p.decide(ctx, actor, ability, target, contexts)
	if err != nil {
		return nil, err
	}
	if decision != nil {
		decision.trace.redacted = redacted
	}
	if remember && !dynamic {
		s.rememberDecision(key, decision, revision)
	}
	finish(decision)

	return decision, nil
}

// countingContexts returns the contexts whose roles count in a check on
// target: the active ones, and of those only the ones a record names when it
// names its contexts.
func countingContexts(ctx context.Context, target *Target) ([]Target, error) {
	active := activeContexts(ctx)
	if target == nil || target.declared == nil {
		return active, nil
	}
	if target.declared.err != nil {
		return nil, target.declared.err
	}

	var counting []Target
	for _, c := range active {
		if slices.ContainsFunc(target.declared.contexts, func(named Target) bool {
			return named.Type == c.Type && named.Key.String() == c.Key.String()
		}) {
			counting = append(counting, c)
		}
	}

	return counting, nil
}

func (p *PBAC) decide(ctx context.Context, actor *Target, ability string, target *Target, contexts []Target) (*Decision, bool, error) {
	var trace Trace

	permission, err := p.findPermission(ctx, ability)
	if err != nil {
		return nil, false, err
	}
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
		role, dynamic, err = p.grantingRole(ctx, *actor, *permission, target, contexts)
		if err != nil {
			return nil, dynamic, err
		}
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
	trace.add("role_permission_query", Field{"allowed", role != nil}, Field{"targeted", target != nil})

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
	}
	part(ability)
	set(activeContexts(ctx))
	switch {
	case target == nil:
		key.WriteByte('-')
	case target.declared == nil:
		part(target.Type)
		part(target.Key.String())
		key.WriteByte('*')
	default:
		part(target.Type)
		part(target.Key.String())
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
