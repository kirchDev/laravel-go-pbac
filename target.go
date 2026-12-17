package pbac

import (
	"context"
	"database/sql"
	"reflect"

	"go.laravel.com/db"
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

	declared *declaration
	resolver HasContexts
	record   any
	origin   *sql.DB
	draft    bool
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

// TargetOf snapshots a model's morph type and current ID. Capture it before
// changing the ID if the check should use the stored identity. Pass
// [Target.Draft] for a new record with a preassigned ID. Policies and grant
// conditions receive the original model pointer, and PBAC re-evaluates
// [HasContexts] when using the snapshot as a record.
func TargetOf[T any](m *T) Target {
	if m == nil {
		return Target{}
	}
	target := Target{record: m}
	value := reflect.ValueOf(m).Elem()
	if value.Kind() != reflect.Struct {
		return target
	}
	target.Type = morphName(reflect.ValueOf(m))
	if field, err := model.KeyField(value.Type()); err == nil {
		if id, err := value.FieldByIndexErr(field.Index); err == nil {
			target.Key, _ = KeyOf(id.Interface())
		}
	}
	target.draft = target.Key.String() == "0"
	target.resolver, _ = any(m).(HasContexts)

	return target
}

// Draft returns a record that has no stored identity for authorization.
// Its context declarations, policies and conditions can still apply.
func (t Target) Draft() Target {
	t.draft = true

	return t
}

// OnConnection associates the holder with the given context's database.
// Authorization uses this identity to keep equal keys on different
// databases separate. Targets and role contexts can live on any database.
func (t Target) OnConnection(ctx context.Context) Target {
	t.origin = db.From(db.Writer(ctx)).Pool()

	return t
}

func (p *PBAC) holderMatches(ctx context.Context, actor Target) bool {
	return matchesStorage(ctx, actor.origin)
}

func (t Target) identified() bool {
	return !t.draft && t.Type != "" && t.Key.String() != ""
}

func (t Target) resolveContexts() *Target {
	if t.resolver != nil {
		t.declared = declaredContexts(t.resolver)
	}

	return &t
}

func declaredContexts(record HasContexts) (declared *declaration) {
	defer func() {
		if declared == nil {
			_ = recover()
			declared = &declaration{err: &InvalidContextError{Reason: "could not resolve the record's contexts"}}
		}
	}()

	return targetDeclaration(record.PBACContexts())
}

// A relationship can name optional contexts. A missing relationship adds
// no scope, while an invalid non-null context fails resolution.
func targetDeclaration(contexts []any) *declaration {
	present := make([]any, 0, len(contexts))
	for _, candidate := range contexts {
		if candidate == nil {
			continue
		}
		value := reflect.ValueOf(candidate)
		if value.Kind() == reflect.Pointer && value.IsNil() {
			continue
		}
		present = append(present, candidate)
	}
	set, err := contextSet(present)

	return &declaration{contexts: set, err: err}
}

// Within returns the target as a record that belongs to contexts, each a
// model or a *Target, for a target built by hand. Called without contexts, it
// is a record that belongs to none, for which only global roles count; a
// target it was never called on is not limited by contexts at all.
//
// A context that can't be used makes every check on the record deny with
// [ReasonContextResolutionFailed].
func (t Target) Within(contexts ...any) Target {
	t.resolver = nil
	t.declared = targetDeclaration(contexts)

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
