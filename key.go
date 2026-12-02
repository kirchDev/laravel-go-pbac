package pbac

import (
	"database/sql/driver"
	"fmt"
	"reflect"
	"strconv"

	"go.laravel.com/str"

	"github.com/kirchDev/laravel-go-pbac/migrations"
)

// KeyType is how a key is stored: [KeyID], [KeyUUID] or [KeyULID].
type KeyType = migrations.KeyType

// The key types a [Config]'s Keys may name.
const (
	KeyID   = migrations.ID
	KeyUUID = migrations.UUID
	KeyULID = migrations.ULID
)

// Key is a role, permission, organisation or model key: an integer, or a
// UUID or ULID as text. The zero Key is no key, which the database stores as
// NULL.
type Key struct {
	id   int64
	text string
	kind keyKind
}

type keyKind uint8

const (
	noKey keyKind = iota
	intKey
	textKey
)

// IntKey returns the integer key id.
func IntKey(id int64) Key { return Key{id: id, kind: intKey} }

// TextKey returns the text key text, such as a UUID or a ULID.
func TextKey(text string) Key { return Key{text: text, kind: textKey} }

// KeyOf converts v to a Key. It accepts a Key, every integer type, a string,
// a []byte and anything with a String method, such as a UUID type. A nil v is
// the zero Key.
func KeyOf(v any) (Key, error) {
	switch v := v.(type) {
	case nil:
		return Key{}, nil
	case Key:
		return v, nil
	case *Key:
		if v == nil {
			return Key{}, nil
		}

		return *v, nil
	case string:
		return TextKey(v), nil
	case []byte:
		return TextKey(string(v)), nil
	case fmt.Stringer:
		return TextKey(v.String()), nil
	}

	value := reflect.ValueOf(v)
	switch value.Kind() {
	case reflect.Int, reflect.Int8, reflect.Int16, reflect.Int32, reflect.Int64:
		return IntKey(value.Int()), nil
	case reflect.Uint, reflect.Uint8, reflect.Uint16, reflect.Uint32, reflect.Uint64:
		return IntKey(int64(value.Uint())), nil // database keys fit in an int64
	case reflect.Pointer:
		if value.IsNil() {
			return Key{}, nil
		}

		return KeyOf(value.Elem().Interface())
	default:
		return Key{}, fmt.Errorf("pbac: a key is an integer or a string, not a %T", v)
	}
}

// mustKey is [KeyOf] for keys the caller already holds as the documented
// types. It panics otherwise, since that is a bug in the calling code.
func mustKey(v any) Key {
	key, err := KeyOf(v)
	if err != nil {
		panic(err)
	}

	return key
}

// parseKey reads a key typed on the command line for a column of kind.
func parseKey(text string, kind KeyType) Key {
	if kind == KeyID {
		if id, err := strconv.ParseInt(text, 10, 64); err == nil {
			return IntKey(id)
		}
	}

	return TextKey(text)
}

// generateKey returns a new primary key of kind, or the zero Key when the
// database assigns it.
func generateKey(kind KeyType) Key {
	switch kind {
	case KeyUUID:
		return TextKey(str.UUID7())
	case KeyULID:
		return TextKey(str.ULID())
	default:
		return Key{}
	}
}

// IsZero reports whether k is no key.
func (k Key) IsZero() bool { return k.kind == noKey }

// Int returns the integer key and whether k is one.
func (k Key) Int() (int64, bool) { return k.id, k.kind == intKey }

// String returns the key as text, or "" for the zero Key.
func (k Key) String() string {
	switch k.kind {
	case intKey:
		return strconv.FormatInt(k.id, 10)
	case textKey:
		return k.text
	default:
		return ""
	}
}

// Value binds the key in a query: an int64, a string, or NULL.
func (k Key) Value() (driver.Value, error) {
	switch k.kind {
	case intKey:
		return k.id, nil
	case textKey:
		return k.text, nil
	default:
		return nil, nil
	}
}

// Scan reads a key from a column of any of the key types.
func (k *Key) Scan(src any) error {
	switch v := src.(type) {
	case nil:
		*k = Key{}
	case int64:
		*k = IntKey(v)
	case string:
		*k = TextKey(v)
	case []byte:
		*k = TextKey(string(v))
	default:
		key, err := KeyOf(v)
		if err != nil {
			return err
		}
		*k = key
	}

	return nil
}

// bind returns the key as a query argument: nil for the zero Key, so a
// comparison with it becomes IS NULL where the query says so.
func (k Key) bind() any {
	value, _ := k.Value()

	return value
}
