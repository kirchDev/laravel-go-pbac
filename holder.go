package pbac

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"slices"

	"go.laravel.com/db"
)

// Every model can hold roles; nothing needs to be declared on it. The
// functions below take the model, such as &user, or a *Target for a model the
// caller only knows by morph type and key.
//
// Each works in exactly one place. The plain functions take it from the one
// active context; with no active context or several they return a
// [*PlaceRequiredError] before anything is written, and never fall back to
// the global roles. The functions ending in In name the place: [Global] or
// [In] a context.

// actorOf identifies m: as itself when it is a *Target, else by [TargetOf].
func actorOf[T any](m *T) Target {
	if target, ok := any(m).(*Target); ok {
		return *target
	}

	return TargetOf(m)
}

// AssignRole gives m the roles of the one active context. Assigning a role m
// already has changes nothing. A role that can't be found in that context
// leaves m's roles as they were.
func AssignRole[T any](ctx context.Context, m *T, roles ...RoleRef) error {
	return changeRoles(ctx, nil, actorOf(m), roles, (*PBAC).assign)
}

// AssignRoleIn gives m the roles of place.
func AssignRoleIn[T any](ctx context.Context, place Place, m *T, roles ...RoleRef) error {
	return changeRoles(ctx, &place, actorOf(m), roles, (*PBAC).assign)
}

// RemoveRole takes the roles of the one active context away from m.
func RemoveRole[T any](ctx context.Context, m *T, roles ...RoleRef) error {
	return changeRoles(ctx, nil, actorOf(m), roles, (*PBAC).remove)
}

// RemoveRoleIn takes the roles of place away from m.
func RemoveRoleIn[T any](ctx context.Context, place Place, m *T, roles ...RoleRef) error {
	return changeRoles(ctx, &place, actorOf(m), roles, (*PBAC).remove)
}

// SyncRoles replaces the roles m has in the one active context, and leaves
// its roles of every other place alone. Passing no roles clears m's roles of
// that context.
func SyncRoles[T any](ctx context.Context, m *T, roles ...RoleRef) error {
	return changeRoles(ctx, nil, actorOf(m), roles, (*PBAC).sync)
}

// SyncRolesIn replaces the roles m has in place, and leaves its roles of
// every other place alone.
func SyncRolesIn[T any](ctx context.Context, place Place, m *T, roles ...RoleRef) error {
	return changeRoles(ctx, &place, actorOf(m), roles, (*PBAC).sync)
}

// HasRole reports whether m has role in the one active context. A role that
// can't be found there is one m doesn't have, and so is any role while no
// context or several are active.
func HasRole[T any](ctx context.Context, m *T, role RoleRef) (bool, error) {
	place, err := activePlace(ctx)
	if err != nil {
		return false, nil
	}

	return From(ctx).hasRole(ctx, place, actorOf(m), role)
}

// HasRoleIn reports whether m has role in place.
func HasRoleIn[T any](ctx context.Context, place Place, m *T, role RoleRef) (bool, error) {
	if err := place.valid(); err != nil {
		return false, err
	}

	return From(ctx).hasRole(ctx, place, actorOf(m), role)
}

// Roles returns every role assigned to m, in any place, ordered by name.
func Roles[T any](ctx context.Context, m *T) ([]Role, error) {
	return From(ctx).roleList(ctx, actorOf(m))
}

// PermissionNames returns the names of the permissions that m's global roles
// and its roles of the active contexts grant for every model, sorted.
func PermissionNames[T any](ctx context.Context, m *T) ([]string, error) {
	return From(ctx).untargetedPermissionNames(ctx, actorOf(m))
}

func (p *PBAC) hasRole(ctx context.Context, place Place, actor Target, ref RoleRef) (bool, error) {
	role, err := p.resolve(ctx, place, ref)
	if isLookupFailure(err) {
		return false, nil
	}
	if err != nil {
		return false, err
	}

	return p.assignment(actor).WhereEq(p.config.Columns.RolePivotKey, role.ID.bind()).Exists(ctx)
}

// changeRoles runs one change of actor's roles in one place: the named one,
// else the one active context.
//
// The change is one transaction that first takes the holder's lock, so two
// changes of one holder's roles run one after the other and neither leaves a
// partial set behind. The holder's own row is never locked: it may live in
// another database, or not exist as a row at all.
func changeRoles(
	ctx context.Context,
	named *Place,
	actor Target,
	roles []RoleRef,
	apply func(p *PBAC, ctx context.Context, place Place, actor Target, keys []Key) error,
) error {
	place, err := activePlace(ctx)
	if named != nil {
		place, err = *named, named.valid()
	}
	if err != nil {
		return err
	}

	p := From(ctx)
	defer ForgetCached(ctx)

	return db.Transaction(ctx, func(ctx context.Context) error {
		if err := p.lockHolder(ctx, actor); err != nil {
			return err
		}
		keys, err := p.resolveKeys(ctx, place, roles)
		if err != nil {
			return err
		}

		return apply(p, ctx, place, actor, keys)
	})
}

// lockHolder makes the current transaction wait for every other change of
// actor's roles and makes those wait for it: writing the holder's row in the
// lock table takes a row lock on every database, whether the row is new or
// not.
func (p *PBAC) lockHolder(ctx context.Context, actor Target) error {
	sum := sha256.Sum256([]byte(actor.Type + "\x00" + actor.Key.String()))
	_, err := db.Table(p.config.Tables.AssignmentLocks).Upsert(ctx,
		[]db.Values{{"holder": hex.EncodeToString(sum[:])}}, []string{"holder"}, []string{"holder"})

	return err
}

// resolveKeys looks every role up in place and returns their keys without
// duplicates.
func (p *PBAC) resolveKeys(ctx context.Context, place Place, roles []RoleRef) ([]Key, error) {
	keys := make([]Key, 0, len(roles))
	for _, ref := range roles {
		role, err := p.resolve(ctx, place, ref)
		if err != nil {
			return nil, err
		}
		if !slices.Contains(keys, role.ID) {
			keys = append(keys, role.ID)
		}
	}

	return keys, nil
}

// assignment is the assignment table's rows of actor.
func (p *PBAC) assignment(actor Target) *db.Query {
	return db.Table(p.config.Tables.ModelHasRoles).
		WhereEq("model_type", actor.Type).
		WhereEq(p.config.Columns.ModelMorphKey, actor.Key.bind())
}

func binds(keys []Key) []any {
	values := make([]any, len(keys))
	for i, key := range keys {
		values[i] = key.bind()
	}

	return values
}

// assign adds the assignments actor doesn't have yet. The holder's lock keeps
// another change from adding the same one in between.
func (p *PBAC) assign(ctx context.Context, _ Place, actor Target, keys []Key) error {
	if len(keys) == 0 {
		return nil
	}
	columns := p.config.Columns

	held, err := p.assignment(actor).WhereIn(columns.RolePivotKey, binds(keys)).Pluck[Key](ctx, columns.RolePivotKey)
	if err != nil {
		return err
	}
	var rows []db.Values
	for _, key := range keys {
		if !slices.Contains(held, key) {
			rows = append(rows, db.Values{
				columns.RolePivotKey:  key.bind(),
				"model_type":          actor.Type,
				columns.ModelMorphKey: actor.Key.bind(),
			})
		}
	}
	if len(rows) == 0 {
		return nil
	}

	return db.Table(p.config.Tables.ModelHasRoles).Insert(ctx, rows...)
}

func (p *PBAC) remove(ctx context.Context, _ Place, actor Target, keys []Key) error {
	if len(keys) == 0 {
		return nil
	}
	_, err := p.assignment(actor).WhereIn(p.config.Columns.RolePivotKey, binds(keys)).Delete(ctx)

	return err
}

func (p *PBAC) sync(ctx context.Context, place Place, actor Target, keys []Key) error {
	role := p.config.Columns.RolePivotKey
	stale := p.assignment(actor).
		WhereIn(role, inPlace(db.Table(p.config.Tables.Roles).Select("id"), place, ""))
	if len(keys) > 0 {
		stale = stale.WhereNotIn(role, binds(keys))
	}
	if _, err := stale.Delete(ctx); err != nil {
		return err
	}

	return p.assign(ctx, place, actor, keys)
}
