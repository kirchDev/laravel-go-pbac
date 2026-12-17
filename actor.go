package pbac

import (
	"context"
	"fmt"
	"net/http"
)

// HasPBACActor lets a login select the model PBAC authorizes. Implement it
// on the login passed to an Ability or a discovery or batch function.
// Return the identity of an existing model, usually with [TargetOf].
type HasPBACActor interface {
	PBACActor(context.Context) (*Target, error)
}

// ActorResolutionError reports a failed login-to-actor mapping.
type ActorResolutionError struct{ Cause error }

func (e *ActorResolutionError) Error() string {
	if e.Cause != nil {
		return fmt.Sprintf("pbac: could not resolve the login's actor: %v", e.Cause)
	}

	return "pbac: expected an actor with a stored model identity"
}

func (e *ActorResolutionError) Unwrap() error { return e.Cause }

// StatusCode is 403.
func (*ActorResolutionError) StatusCode() int { return http.StatusForbidden }

func directActor[A any](actor *A) *Target {
	if actor == nil {
		return nil
	}
	identity := actorOf(actor)
	if identity.record == nil {
		identity.record = actor
	}

	return &identity
}

func resolveActor[A any](ctx context.Context, login *A) (*Target, error) {
	if login == nil {
		return nil, nil
	}
	mapper, ok := any(login).(HasPBACActor)
	if !ok {
		return directActor(login), nil
	}

	return mappedActor(ctx, mapper)
}

func mappedActor(ctx context.Context, mapper HasPBACActor) (actor *Target, err error) {
	defer func() {
		if recover() != nil {
			actor, err = nil, &ActorResolutionError{}
		}
	}()
	actor, err = mapper.PBACActor(ctx)
	if err != nil {
		return nil, &ActorResolutionError{Cause: err}
	}
	if actor == nil || !actor.identified() {
		return nil, &ActorResolutionError{}
	}

	return actor, nil
}
