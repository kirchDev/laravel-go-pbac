package pbac

import (
	"fmt"
	"reflect"

	"go.laravel.com/model"
)

// Target is a model as PBAC stores it: its morph type and its key. It
// identifies both the model that holds roles, such as a user, and the model a
// grant is limited to, such as one post.
type Target struct {
	// Type is the morph type, such as user. A model's morph type is its type
	// name in snake case, unless the model has a MorphName method.
	Type string
	// Key is the model's primary key.
	Key Key
}

// TargetOf identifies m by its morph type and its ID field. It panics when T
// isn't a model, because that is a bug in the calling code.
func TargetOf[T any](m *T) Target {
	field, err := model.KeyField(reflect.TypeFor[T]())
	if err != nil {
		panic(fmt.Sprintf("pbac: %v", err))
	}

	return Target{
		Type: model.MorphName[T](),
		Key:  mustKey(reflect.ValueOf(m).Elem().FieldByIndex(field.Index).Interface()),
	}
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
