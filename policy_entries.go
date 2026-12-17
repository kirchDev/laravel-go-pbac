package pbac

import (
	"context"
	"errors"
	"regexp"
	"strconv"

	"go.laravel.com/db"
)

// PolicySettings describes where a registered access policy applies. A nil
// Context applies everywhere. Otherwise pass a context model or *Target.
// Permissions contains existing permission names. An empty list matches
// nothing unless AllPermissions is set.
type PolicySettings struct {
	Name           string
	Audience       PolicyAudience
	AllPermissions bool
	Permissions    []string
	Context        any
}

// CreatePolicyEntry stores settings and their permission links together.
// The new entry starts enabled.
func CreatePolicyEntry(ctx context.Context, settings PolicySettings) (Key, error) {
	return From(ctx).savePolicyEntry(ctx, Key{}, settings)
}

// ReplacePolicyEntry replaces an existing entry and all its permission links
// together, preserving its enabled switch.
func ReplacePolicyEntry(ctx context.Context, id Key, settings PolicySettings) error {
	p := From(ctx)
	id, err := p.policyID(id.String())
	if err != nil {
		return err
	}
	_, err = p.savePolicyEntry(ctx, id, settings)

	return err
}

func (p *PBAC) savePolicyEntry(ctx context.Context, id Key, settings PolicySettings) (Key, error) {
	ctx = p.storage(ctx)
	if p.registeredPolicy(settings.Name) == nil {
		return Key{}, &InvalidPolicyEntryError{Reason: "Unregistered access policy [" + settings.Name + "]."}
	}
	switch settings.Audience {
	case PolicyUsers, PolicyGuests, PolicyAll:
	default:
		return Key{}, &InvalidPolicyEntryError{Reason: "Choose users, guests or all for the policy audience."}
	}

	values := db.Values{
		"name": settings.Name, "applies_to": string(settings.Audience), "all_permissions": settings.AllPermissions,
		"context_type": nil, "context_id": nil,
	}
	if settings.Context != nil {
		scope, _, err := contextOf(settings.Context)
		if err != nil {
			return Key{}, err
		}
		values["context_type"], values["context_id"] = scope.Type, scope.Key.String()
	}

	defer ForgetCached(ctx)

	return db.TransactionValue(ctx, func(ctx context.Context) (Key, error) {
		table := db.Table(p.config.Tables.Policies)
		if !id.IsZero() {
			if err := lockPolicyEntry(ctx, table.WhereEq("id", id.bind()), id); err != nil {
				return Key{}, err
			}
		}

		permissions, err := p.policyPermissions(ctx, settings.Permissions)
		if err != nil {
			return Key{}, err
		}
		if id.IsZero() {
			id, err = p.insertRow(ctx, table, values)
		} else {
			_, err = table.WhereEq("id", id.bind()).Update(ctx, values)
		}
		if err != nil {
			return Key{}, err
		}

		s := p.config.Schema
		links := db.Table(s.Tables.PolicyHasPermissions)
		policyKey := s.PolicyPivotKey()
		if _, err := links.WhereEq(policyKey, id.bind()).Delete(ctx); err != nil {
			return Key{}, err
		}
		rows := make([]db.Values, 0, len(permissions))
		for _, permission := range permissions {
			rows = append(rows, db.Values{policyKey: id.bind(), s.Columns.PermissionPivotKey: permission.bind()})
		}
		if len(rows) > 0 {
			if err := links.Insert(ctx, rows...); err != nil {
				return Key{}, err
			}
		}

		return id, nil
	})
}

func (p *PBAC) policyPermissions(ctx context.Context, names []string) ([]Key, error) {
	keys := make([]Key, 0, len(names))
	seen := make(map[Key]bool, len(names))
	for _, name := range names {
		permission, err := p.findPermission(ctx, name)
		if err != nil {
			return nil, err
		}
		if permission == nil {
			return nil, &PermissionNotFoundError{Name: name}
		}
		if !seen[permission.ID] {
			keys = append(keys, permission.ID)
			seen[permission.ID] = true
		}
	}

	return keys, nil
}

// SetPolicyEntryEnabled switches a stored entry on or off. The policy's
// application code can be absent.
func SetPolicyEntryEnabled(ctx context.Context, id Key, enabled bool) error {
	return From(ctx).changePolicyEntry(ctx, id, func(ctx context.Context, entry *db.Query, _ Key) error {
		_, err := entry.Update(ctx, db.Values{"enabled": enabled})

		return err
	})
}

// DeletePolicyEntry removes a stored entry and its permission links together.
// The policy's application code can be absent.
func DeletePolicyEntry(ctx context.Context, id Key) error {
	p := From(ctx)

	return p.changePolicyEntry(ctx, id, func(ctx context.Context, entry *db.Query, id Key) error {
		s := p.config.Schema
		if _, err := db.Table(s.Tables.PolicyHasPermissions).WhereEq(s.PolicyPivotKey(), id.bind()).Delete(ctx); err != nil {
			return err
		}
		_, err := entry.Delete(ctx)

		return err
	})
}

func (p *PBAC) changePolicyEntry(ctx context.Context, id Key, change func(context.Context, *db.Query, Key) error) error {
	ctx = p.storage(ctx)
	id, err := p.policyID(id.String())
	if err != nil {
		return err
	}
	defer ForgetCached(ctx)

	return db.Transaction(ctx, func(ctx context.Context) error {
		entry := db.Table(p.config.Tables.Policies).WhereEq("id", id.bind())
		if err := lockPolicyEntry(ctx, entry, id); err != nil {
			return err
		}

		return change(ctx, entry, id)
	})
}

func lockPolicyEntry(ctx context.Context, entry *db.Query, id Key) error {
	_, err := entry.Select("id").LockForUpdate().First[Key](ctx)
	var missing *db.NotFoundError
	if errors.As(err, &missing) {
		return &PolicyEntryNotFoundError{ID: id}
	}

	return err
}

var (
	policyUUID = regexp.MustCompile(`(?i)^[0-9a-f]{8}(-[0-9a-f]{4}){3}-[0-9a-f]{12}$`)
	policyULID = regexp.MustCompile(`(?i)^[0-7][0-9A-HJKMNP-TV-Z]{25}$`)
)

func (p *PBAC) policyID(text string) (Key, error) {
	switch p.config.Keys.Primary {
	case KeyUUID:
		if policyUUID.MatchString(text) {
			return TextKey(text), nil
		}
	case KeyULID:
		if policyULID.MatchString(text) {
			return TextKey(text), nil
		}
	default:
		if id, err := strconv.ParseInt(text, 10, 64); err == nil && id > 0 {
			return IntKey(id), nil
		}
	}

	return Key{}, &InvalidPolicyEntryError{Reason: "Invalid policy entry ID [" + text + "]."}
}
