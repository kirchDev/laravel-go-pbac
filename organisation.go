package pbac

import "context"

type organisationKey struct{}

// organisationScope is what WithOrganisation and WithoutOrganisation store:
// an explicit scope, so a context scoped to no organisation is told apart
// from one nobody scoped.
type organisationScope struct {
	key Key
}

// WithOrganisation returns a context in which organisation is the active
// organisation: checks see its roles as well as the global ones. organisation
// is the organisation's key, as [KeyOf] accepts it; nil is no organisation.
//
// The scope ends with the context, so it never carries over into another
// request or job.
func WithOrganisation(ctx context.Context, organisation any) context.Context {
	return context.WithValue(ctx, organisationKey{}, organisationScope{key: mustKey(organisation)})
}

// WithoutOrganisation returns a context with no active organisation, so only
// global roles apply, even where [Config.ResolveOrganisation] would find one.
func WithoutOrganisation(ctx context.Context) context.Context {
	return context.WithValue(ctx, organisationKey{}, organisationScope{})
}

// CurrentOrganisation returns the active organisation in ctx: the one
// [WithOrganisation] set, or else the one [Config.ResolveOrganisation]
// returns. It reports false when none is active.
func CurrentOrganisation(ctx context.Context) (Key, bool) {
	if scope, ok := ctx.Value(organisationKey{}).(organisationScope); ok {
		return scope.key, !scope.key.IsZero()
	}

	resolve := From(ctx).config.ResolveOrganisation
	if resolve == nil {
		return Key{}, false
	}
	organisation, ok := resolve(ctx)
	if !ok {
		return Key{}, false
	}
	key := mustKey(organisation)

	return key, !key.IsZero()
}
