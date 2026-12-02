package pbac

import (
	"context"
	"log/slog"

	"go.laravel.com/auth"
	"go.laravel.com/config"
)

// Inspect decides whether actor may use ability, for every model or on
// target. actor is a model, such as &user, or a *Target.
//
// It returns a nil Decision when no permission is named ability and
// [Config.ManageExistingPermissionsOnly] is on: PBAC doesn't manage that
// ability, so the caller's own rules decide. Within a unit of work, a repeated
// check is answered from memory.
func Inspect[A any](ctx context.Context, actor *A, ability string, target ...Target) (*Decision, error) {
	return From(ctx).inspect(ctx, actorOf(actor), ability, first(target))
}

// Allows reports whether actor may use ability, for every model or on
// target. An ability PBAC doesn't manage is denied.
func Allows[A any](ctx context.Context, actor *A, ability string, target ...Target) (bool, error) {
	decision, err := Inspect(ctx, actor, ability, target...)

	return decision != nil && decision.Allowed(), err
}

// Ability returns an auth.Ability that PBAC decides, for a policy to return:
//
//	func PublishPost(ctx context.Context, post *models.Post) auth.Ability[models.User] {
//		return pbac.Ability[models.User](ctx, "posts.publish", pbac.TargetOf(post))
//	}
//
// A denial carries the reason code as its message. An ability PBAC doesn't
// manage is denied with pbac.permission_not_found; [AbilityOr] lets a rule of
// the application's own decide it instead.
func Ability[U any](ctx context.Context, ability string, target ...Target) auth.Ability[U] {
	return AbilityOr[U](ctx, ability, nil, target...)
}

// AbilityOr returns an auth.Ability that PBAC decides when it manages
// ability, and fallback decides otherwise:
//
//	func UpdatePost(ctx context.Context, post *models.Post) auth.Ability[models.User] {
//		return pbac.AbilityOr(ctx, "posts.update", func(user *models.User) error {
//			return auth.Allow(user.ID == post.UserID)
//		}, pbac.TargetOf(post))
//	}
//
// Until a permission named ability exists, fallback keeps deciding; from then
// on PBAC does. With [Config.FallbackToPolicies] off or a nil fallback, an
// ability PBAC doesn't manage is denied with pbac.permission_not_found.
func AbilityOr[U any](ctx context.Context, ability string, fallback auth.Ability[U], target ...Target) auth.Ability[U] {
	return func(user *U) error {
		decision, err := Inspect(ctx, user, ability, target...)
		if err != nil {
			return err
		}
		if decision != nil {
			return decision.Err()
		}
		if fallback != nil && From(ctx).config.FallbackToPolicies {
			return fallback(user)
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

func (p *PBAC) inspect(ctx context.Context, actor Target, ability string, target *Target) (*Decision, error) {
	s := storeOf(ctx)
	redacted := TraceRedacted(ctx)
	key := p.cacheKey(ctx, actor, ability, target)

	if decision, ok := s.decision(key); ok {
		if decision != nil {
			decision = decision.withRedaction(redacted)
		}
		s.remember(decision)

		return decision, nil
	}

	decision, err := p.decide(ctx, actor, ability, target)
	if err != nil {
		return nil, err
	}
	if decision != nil {
		decision.trace.redacted = redacted
	}
	s.rememberDecision(key, decision)
	s.remember(decision)
	p.log(ctx, actor, ability, decision)

	return decision, nil
}

func (p *PBAC) decide(ctx context.Context, actor Target, ability string, target *Target) (*Decision, error) {
	var trace Trace

	permission, err := p.findPermission(ctx, ability)
	if err != nil {
		return nil, err
	}
	if permission == nil {
		trace.add("permission_not_managed", Field{"ability", ability})
		if p.config.ManageExistingPermissionsOnly {
			return nil, nil
		}

		return &Decision{reason: ReasonPermissionNotFound, trace: trace}, nil
	}

	allowed, err := p.actorHasPermission(ctx, actor, permission.ID, target)
	if err != nil {
		return nil, err
	}
	trace.add("role_permission_query", Field{"allowed", allowed}, Field{"targeted", target != nil})

	if allowed {
		trace.add("role_permission_allowed")

		return &Decision{allowed: true, reason: ReasonRolePermissionAllowed, trace: trace}, nil
	}
	trace.add("no_matching_role_permission")

	return &Decision{reason: ReasonNoMatchingRolePermission, trace: trace}, nil
}

// cacheKey is everything a decision depends on. The organisation is part of
// it, so a decision made in one organisation is never reused in another.
func (p *PBAC) cacheKey(ctx context.Context, actor Target, ability string, target *Target) string {
	key := actor.String() + "\x00" + ability + "\x00"
	if organisation, ok := CurrentOrganisation(ctx); ok {
		key += organisation.String()
	}
	key += "\x00"
	if target != nil {
		key += target.String()
	}

	return key
}

// log writes a fresh decision to the application's log when the settings ask
// for it.
func (p *PBAC) log(ctx context.Context, actor Target, ability string, decision *Decision) {
	cfg := p.config
	if decision == nil || !cfg.LogDecisions || cfg.LogOn == LogDenials && decision.Allowed() {
		return
	}

	var organisation any
	if key, ok := CurrentOrganisation(ctx); ok {
		organisation = key.String()
	}
	slog.Default().Log(ctx, cfg.LogLevel, "pbac.decision",
		"allowed", decision.Allowed(),
		"reason", decision.Reason(),
		"ability", ability,
		"actor", actor.String(),
		"organisation_id", organisation,
		"trace", decision.Trace().Formatted(),
	)
}
