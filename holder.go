package pbac

import (
	"context"
	"slices"

	"go.laravel.com/db"
)

// Every model can hold roles; nothing needs to be declared on it. The
// functions below take the model, such as &user, or a *Target for a model the
// caller only knows by morph type and key.

// actorOf identifies m: as itself when it is a *Target, else by [TargetOf].
func actorOf[T any](m *T) Target {
	if target, ok := any(m).(*Target); ok {
		return *target
	}

	return TargetOf(m)
}

// AssignRole gives m the roles. Assigning a role m already has changes
// nothing. Every role is looked up before anything is written, so a role that
// can't be found leaves m's roles as they were.
func AssignRole[T any](ctx context.Context, m *T, roles ...RoleRef) error {
	return From(ctx).assign(ctx, actorOf(m), roles)
}

// RemoveRole takes the roles away from m.
func RemoveRole[T any](ctx context.Context, m *T, roles ...RoleRef) error {
	return From(ctx).remove(ctx, actorOf(m), roles)
}

// SyncRoles replaces m's roles in the active organisation, leaving global
// and other organisations' assignments alone even if their roles are passed.
// With organisations disabled or none active, it replaces all of m's roles.
// Passing no roles clears the assignments in that scope.
func SyncRoles[T any](ctx context.Context, m *T, roles ...RoleRef) error {
	return From(ctx).sync(ctx, actorOf(m), roles)
}

// HasRole reports whether m has role. A role that can't be found is one m
// doesn't have.
func HasRole[T any](ctx context.Context, m *T, role RoleRef) (bool, error) {
	p := From(ctx)
	found, err := role.resolve(ctx, p)
	if isLookupFailure(err) {
		return false, nil
	}
	if err != nil {
		return false, err
	}

	return p.assignment(actorOf(m), found.ID).Exists(ctx)
}

// Roles returns every role assigned to m, in any organisation, ordered by
// name.
func Roles[T any](ctx context.Context, m *T) ([]Role, error) {
	return From(ctx).roleList(ctx, actorOf(m))
}

// PermissionNames returns the names of the permissions m's roles grant for
// every model, in the active organisation, sorted.
func PermissionNames[T any](ctx context.Context, m *T) ([]string, error) {
	return From(ctx).untargetedPermissionNames(ctx, actorOf(m))
}

// resolveKeys looks every role up and returns their keys without duplicates.
func (p *PBAC) resolveKeys(ctx context.Context, roles []RoleRef) ([]Key, error) {
	keys := make([]Key, 0, len(roles))
	for _, ref := range roles {
		role, err := ref.resolve(ctx, p)
		if err != nil {
			return nil, err
		}
		if !slices.Contains(keys, role.ID) {
			keys = append(keys, role.ID)
		}
	}

	return keys, nil
}

// assignment is the assignment table's rows of actor, limited to role unless
// it is the zero Key.
func (p *PBAC) assignment(actor Target, role Key) *db.Query {
	columns := p.config.Columns
	q := db.Table(p.config.Tables.ModelHasRoles).
		WhereEq("model_type", actor.Type).
		WhereEq(columns.ModelMorphKey, actor.Key.bind())
	if !role.IsZero() {
		q = q.WhereEq(columns.RolePivotKey, role.bind())
	}

	return q
}

func (p *PBAC) assignmentRows(actor Target, keys []Key) []db.Values {
	rows := make([]db.Values, len(keys))
	for i, key := range keys {
		rows[i] = db.Values{
			p.config.Columns.RolePivotKey:  key.bind(),
			"model_type":                   actor.Type,
			p.config.Columns.ModelMorphKey: actor.Key.bind(),
		}
	}

	return rows
}

func binds(keys []Key) []any {
	values := make([]any, len(keys))
	for i, key := range keys {
		values[i] = key.bind()
	}

	return values
}

func (p *PBAC) assign(ctx context.Context, actor Target, roles []RoleRef) error {
	keys, err := p.resolveKeys(ctx, roles)
	if err != nil || len(keys) == 0 {
		return err
	}

	_, err = db.Table(p.config.Tables.ModelHasRoles).InsertOrIgnore(ctx, p.assignmentRows(actor, keys)...)
	ForgetCached(ctx)

	return err
}

func (p *PBAC) remove(ctx context.Context, actor Target, roles []RoleRef) error {
	keys, err := p.resolveKeys(ctx, roles)
	if err != nil || len(keys) == 0 {
		return err
	}

	_, err = p.assignment(actor, Key{}).WhereIn(p.config.Columns.RolePivotKey, binds(keys)).Delete(ctx)
	ForgetCached(ctx)

	return err
}

// syncRoleScope selects the roles whose assignments a sync may change.
// A nil query means the sync applies to every role.
func (p *PBAC) syncRoleScope(ctx context.Context) *db.Query {
	if p.config.OrganisationEnabled {
		if organisation, ok := CurrentOrganisation(ctx); ok {
			return p.inScope(db.Table(p.config.Tables.Roles).Select("id"), organisation)
		}
	}

	return nil
}

func (p *PBAC) sync(ctx context.Context, actor Target, roles []RoleRef) error {
	keys, err := p.resolveKeys(ctx, roles)
	if err != nil {
		return err
	}

	err = db.Transaction(ctx, func(ctx context.Context) error {
		stale := p.assignment(actor, Key{})
		if scoped := p.syncRoleScope(ctx); scoped != nil {
			stale = stale.WhereIn(p.config.Columns.RolePivotKey, scoped)
			if len(keys) > 0 {
				keys, err = scoped.WhereIn("id", binds(keys)).Pluck[Key](ctx, "id")
				if err != nil {
					return err
				}
			}
		}
		if len(keys) > 0 {
			stale = stale.WhereNotIn(p.config.Columns.RolePivotKey, binds(keys))
		}
		if _, err := stale.Delete(ctx); err != nil || len(keys) == 0 {
			return err
		}
		_, err := db.Table(p.config.Tables.ModelHasRoles).InsertOrIgnore(ctx, p.assignmentRows(actor, keys)...)

		return err
	})
	ForgetCached(ctx)

	return err
}
