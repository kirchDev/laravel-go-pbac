package pbac

import (
	"cmp"
	"context"
	"fmt"
	"reflect"
	"slices"

	"go.laravel.com/db"
	"go.laravel.com/model"
)

// A context is the model a role belongs to, such as a team or a project. It
// is passed like an actor: as the model, such as &team, or as a *Target for
// a model the caller only knows by morph type and key. Two contexts are the
// same one when their morph type and the text of their key are equal.

type contextsKey struct{}

// WithContexts returns a context in which contexts are the active contexts:
// checks count their roles as well as the global ones. It replaces the
// contexts that were active before. Without contexts, only global roles
// count.
//
// The order doesn't matter, and the same context passed twice counts once.
// Two copies of one context that differ in what they store are a
// [*InvalidContextError], as is anything that isn't a model or a *Target;
// the returned context is then ctx itself, with the contexts that were
// active before.
//
// The contexts end with the returned context, so they never carry over into
// another request or job.
func WithContexts(ctx context.Context, contexts ...any) (context.Context, error) {
	set, err := contextSet(contexts)
	if err != nil {
		return ctx, err
	}

	return context.WithValue(ctx, contextsKey{}, set), nil
}

// Contexts returns the active contexts in ctx, ordered by morph type and key.
func Contexts(ctx context.Context) []Target {
	return slices.Clone(activeContexts(ctx))
}

func activeContexts(ctx context.Context) []Target {
	set, _ := ctx.Value(contextsKey{}).([]Target)

	return set
}

// contextSet returns contexts as targets without duplicates, ordered by morph
// type and key text. The whole set is checked before any of it is used.
func contextSet(contexts []any) ([]Target, error) {
	type entry struct {
		target Target
		stored reflect.Value
	}
	seen := map[[2]string]entry{}
	set := make([]Target, 0, len(contexts))

	for _, c := range contexts {
		target, stored, err := contextOf(c)
		if err != nil {
			return nil, err
		}

		identity := [2]string{target.Type, target.Key.String()}
		earlier, duplicate := seen[identity]
		if !duplicate {
			seen[identity] = entry{target: target, stored: stored}
			set = append(set, target)

			continue
		}
		// Which copy would win is not for the package to guess: a context
		// that reaches a check in two states is a bug in the calling code.
		if !sameCopy(earlier.target, earlier.stored, target, stored) {
			return nil, &InvalidContextError{
				Reason: fmt.Sprintf("the context %s was passed twice with different attributes", target),
			}
		}
	}

	slices.SortFunc(set, func(a, b Target) int {
		return cmp.Or(cmp.Compare(a.Type, b.Type), cmp.Compare(a.Key.String(), b.Key.String()))
	})

	return set, nil
}

// contextOf identifies one context, and returns the model itself for
// comparing copies. A *Target is no model, so it returns none.
func contextOf(c any) (Target, reflect.Value, error) {
	var none reflect.Value
	switch v := c.(type) {
	case nil:
		return Target{}, none, &InvalidContextError{Reason: "a context is a model or a *pbac.Target, found nil"}
	case Target:
		return bareContext(v)
	case *Target:
		if v == nil {
			return Target{}, none, &InvalidContextError{Reason: "a context is a model or a *pbac.Target, found a nil *pbac.Target"}
		}

		return bareContext(*v)
	}

	value := reflect.ValueOf(c)
	if value.Kind() != reflect.Pointer || value.IsNil() || value.Elem().Kind() != reflect.Struct {
		return Target{}, none, &InvalidContextError{
			Reason: fmt.Sprintf("a context is a model, such as &team, or a *pbac.Target, found %T", c),
		}
	}
	field, err := model.KeyField(value.Elem().Type())
	if err != nil {
		return Target{}, none, &InvalidContextError{Reason: err.Error()}
	}
	// The ID may be promoted from an embedded pointer, which is nil in a
	// model nobody filled.
	id, err := value.Elem().FieldByIndexErr(field.Index)
	if err != nil {
		return Target{}, none, &InvalidContextError{
			Reason: fmt.Sprintf("a context needs a key, but the embedded struct that holds the ID of %T is nil", c),
		}
	}
	key, err := KeyOf(id.Interface())
	if err != nil {
		return Target{}, none, &InvalidContextError{Reason: err.Error()}
	}

	target, _, err := bareContext(Target{Type: morphName(value), Key: key})

	return target, value.Elem(), err
}

func bareContext(target Target) (Target, reflect.Value, error) {
	// A model that was never saved has the zero value as its key, which no
	// role can belong to.
	unsaved := target.Key.String() == ""
	if id, ok := target.Key.Int(); ok && id == 0 {
		unsaved = true
	}
	if target.Type == "" || target.Key.IsZero() || unsaved {
		return Target{}, reflect.Value{}, &InvalidContextError{
			Reason: "a context needs a morph type and a key, such as a saved model has",
		}
	}

	return Target{Type: target.Type, Key: target.Key}, reflect.Value{}, nil
}

// morphName is the morph type of the model m points to: what its MorphName
// method returns, else its type name in snake case.
func morphName(m reflect.Value) string {
	if named, ok := m.Interface().(interface{ MorphName() string }); ok {
		return named.MorphName()
	}

	return db.ColumnName(m.Elem().Type().Name())
}

// sameCopy reports whether two contexts of one identity are copies of each
// other: two equal targets, or two models of one type that store the same.
func sameCopy(a Target, aModel reflect.Value, b Target, bModel reflect.Value) bool {
	if !aModel.IsValid() || !bModel.IsValid() {
		return !aModel.IsValid() && !bModel.IsValid() && a == b
	}
	if aModel.Type() != bModel.Type() {
		return false
	}

	// Only the fields mapped to columns are compared. A relation, or a field
	// the database never sees, differs between two loads of the same row.
	for _, field := range db.Fields(aModel.Type()) {
		x, xErr := aModel.FieldByIndexErr(field.Index)
		y, yErr := bModel.FieldByIndexErr(field.Index)
		// An error is a nil embedded struct, which holds no value to compare.
		if (xErr != nil) != (yErr != nil) {
			return false
		}
		if xErr == nil && !reflect.DeepEqual(x.Interface(), y.Interface()) {
			return false
		}
	}

	return true
}

// Place is where a role lives: among the global roles, or in one context.
// A role is created in one place and stays there, and a call that assigns,
// removes, syncs or asks for roles works in exactly one place.
//
// The zero Place is no place; [Global] and [In] return one.
type Place struct {
	global  bool
	context Target
	err     error
}

// Global is the place of the global roles, which count in every check.
func Global() Place { return Place{global: true} }

// In is the place of the roles that belong to context, a model or a *Target.
// A context that can't be used makes every call with the place return a
// [*InvalidContextError].
func In(context any) Place {
	target, _, err := contextOf(context)

	return Place{context: target, err: err}
}

// IsGlobal reports whether the place is the one of the global roles.
func (pl Place) IsGlobal() bool { return pl.global }

// Context returns the context whose roles the place holds, and false for the
// global roles.
func (pl Place) Context() (Target, bool) {
	return pl.context, !pl.global && pl.err == nil && pl.context.Type != ""
}

// String returns global, or the context as type:key, such as team:7.
func (pl Place) String() string {
	if pl.global {
		return "global"
	}

	return pl.context.String()
}

func (pl Place) valid() error {
	if pl.err != nil {
		return pl.err
	}
	if !pl.global && pl.context.Type == "" {
		return &PlaceRequiredError{}
	}

	return nil
}

// activePlace is the one place a call works in when it names none: the only
// active context. With none or several the call can't know which place is
// meant, and it never falls back to the global roles.
func activePlace(ctx context.Context) (Place, error) {
	active := activeContexts(ctx)
	if len(active) != 1 {
		return Place{}, &PlaceRequiredError{Active: len(active)}
	}

	return Place{context: active[0]}, nil
}
