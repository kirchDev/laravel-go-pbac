package pbac

import (
	"fmt"
	"reflect"

	"go.laravel.com/model"
)

// Target is a model as PBAC stores it: its morph type and its key. It
// identifies the model that holds roles, such as a user, the model a grant is
// limited to, such as one post, and a context.
type Target struct {
	// Type is the morph type, such as user. A model's morph type is its type
	// name in snake case, unless the model has a MorphName method.
	Type string
	// Key is the model's primary key.
	Key Key

	// declared is the contexts the record names, and nil for a record that
	// names none.
	declared *declaration
	record   any
}

// declaration is the contexts a record belongs to. It is resolved when the
// target is built, so a check only reads it.
type declaration struct {
	contexts []Target
	err      error
}

// HasContexts is a model that names the contexts it belongs to, such as a
// project that belongs to its team:
//
//	func (p Project) PBACContexts() []any { return []any{&Team{ID: p.TeamID}} }
//
// When such a record is the target of a check, a role of a context counts
// only if that context is active and named by the record; global roles always
// count. A record that names no contexts, an empty list, lets only global
// roles count. A model without the method is not limited this way.
type HasContexts interface {
	PBACContexts() []any
}

// TargetOf identifies m by its morph type and its ID field, with the contexts
// it names when it is a [HasContexts]. Access policies and grant conditions
// receive m as the original record. TargetOf panics when T isn't a model.
func TargetOf[T any](m *T) Target {
	field, err := model.KeyField(reflect.TypeFor[T]())
	if err != nil {
		panic(fmt.Sprintf("pbac: %v", err))
	}

	target := Target{
		Type:   model.MorphName[T](),
		Key:    mustKey(reflect.ValueOf(m).Elem().FieldByIndex(field.Index).Interface()),
		record: m,
	}
	if record, ok := any(m).(HasContexts); ok {
		target.declared = declaredContexts(record)
	}

	return target
}

func declaredContexts(record HasContexts) (declared *declaration) {
	defer func() {
		if declared == nil {
			_ = recover()
			declared = &declaration{err: &InvalidContextError{Reason: "could not resolve the record's contexts"}}
		}
	}()
	set, err := contextSet(record.PBACContexts())

	return &declaration{contexts: set, err: err}
}

// Within returns the target as a record that belongs to contexts, each a
// model or a *Target, for a target built by hand. Called without contexts, it
// is a record that belongs to none, for which only global roles count; a
// target it was never called on is not limited by contexts at all.
//
// A context that can't be used makes every check on the record deny with
// [ReasonPolicyDenied].
func (t Target) Within(contexts ...any) Target {
	set, err := contextSet(contexts)
	t.declared = &declaration{contexts: set, err: err}

	return t
}

// String returns the target as type:key, such as user:1.
func (t Target) String() string {
	return t.Type + ":" + t.Key.String()
}

// first returns the first of targets, or nil. Checks take their target as a
// trailing variadic argument so the common case without one stays short.
func first(targets []Target) *Target {
	if len(targets) == 0 {
		return nil
	}

	return &targets[0]
}
