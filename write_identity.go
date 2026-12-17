package pbac

import (
	"context"
	"fmt"
	"net/http"
)

// InvalidMorphKeyError reports a holder or target key that cannot be stored
// exactly in its configured morph column.
type InvalidMorphKeyError struct {
	Use  string
	Key  Key
	Kind KeyType
}

func (e *InvalidMorphKeyError) Error() string {
	return fmt.Sprintf("pbac: %s key %q cannot be stored exactly with the configured %s morph key type", e.Use, e.Key, e.Kind)
}

// StatusCode is 422.
func (*InvalidMorphKeyError) StatusCode() int { return http.StatusUnprocessableEntity }

func validateMorph(ctx context.Context, target Target, kind KeyType, use string) error {
	if target.Type == "" {
		return &InvalidContextError{Reason: fmt.Sprintf("a %s needs a morph type", use)}
	}
	if target.draft {
		return &InvalidContextError{Reason: fmt.Sprintf("a draft cannot be used as a %s in a write", use)}
	}
	if !fitsMorphKey(ctx, target.Key, kind) {
		return &InvalidMorphKeyError{Use: use, Key: target.Key, Kind: kind}
	}

	return nil
}
