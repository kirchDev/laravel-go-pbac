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
	if m == nil {
		return Target{}
	}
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

// RemoveRole takes the roles of the one active context away from m. A role
// wrapped in [OnlyForRole] removes just the assignment with that limit.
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

// HasRole reports whether m holds or inherits role in the one active
// context. It reports false when the role can't be found in that context,
// or when no context or several are active.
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

// Roles returns every role assigned directly to m, in any place, ordered by name.
func Roles[T any](ctx context.Context, m *T) ([]Role, error) {
	return From(ctx).roleList(ctx, actorOf(m))
}

// PermissionNames returns sorted, distinct names granted unconditionally for
// every model by m's global roles and its direct and inherited roles of active
// contexts.
func PermissionNames[T any](ctx context.Context, m *T) ([]string, error) {
	return From(ctx).untargetedPermissionNames(ctx, actorOf(m))
}

func (p *PBAC) hasRole(ctx context.Context, place Place, actor Target, ref RoleRef) (bool, error) {
	ctx = db.Writer(p.storage(ctx))
	if !p.usableHolder(ctx, actor) {
		return false, nil
	}
	role, err := p.resolve(ctx, place, ref)
	if isLookupFailure(err) {
		return false, nil
	}
	if err != nil {
		return false, err
	}
	rows, err := selectAssignments(ctx, p.effectiveRoles(actor, !place.global).WhereEq("roles.id", role.ID.bind()))
	if err != nil {
		return false, err
	}
	assignments, _, err := p.liveAssignments(ctx, rows)

	return len(assignments) > 0, err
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
	apply func(p *PBAC, ctx context.Context, place Place, actor Target, keys []assignmentKey) error,
) error {
	place, err := activePlace(ctx)
	if named != nil {
		place, err = *named, named.valid()
	}
	if err != nil {
		return err
	}

	p := From(ctx)
	ctx = p.storage(ctx)
	if !p.holderMatches(ctx, actor) {
		return &InvalidContextError{Reason: "the role holder must use the PBAC connection"}
	}
	if err := validateMorph(ctx, actor, p.config.Keys.ModelMorph, "holder"); err != nil {
		return err
	}
	defer ForgetCached(ctx)

	return db.Transaction(ctx, func(ctx context.Context) error {
		if err := p.lockHolder(ctx, actor); err != nil {
			return err
		}
		keys, err := p.resolveAssignments(ctx, place, actor, roles)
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
	_, err := db.Table(p.config.Tables.AssignmentLocks).Upsert(ctx,
		[]db.Values{{"holder": holderLockKey(actor)}}, []string{"holder"}, []string{"holder"})

	return err
}

func holderLockKey(actor Target) string {
	sum := sha256.Sum256([]byte(actor.Type + "\x00" + actor.Key.String()))

	return hex.EncodeToString(sum[:])
}

const assignmentLimit = "only_for_role_id"

type assignmentKey struct {
	Role  Key `db:"role_key"`
	Limit Key `db:"only_for_role_id"`
}

func (p *PBAC) resolveAssignments(ctx context.Context, place Place, actor Target, roles []RoleRef) ([]assignmentKey, error) {
	keys := make([]assignmentKey, 0, len(roles))
	for _, ref := range roles {
		role, err := p.resolve(ctx, place, ref)
		if err != nil {
			return nil, err
		}
		key := assignmentKey{Role: role.ID}
		if restricted, ok := ref.(restrictedRole); ok {
			key.Limit, err = p.resolveLimit(ctx, place, actor, restricted.limit)
			if err != nil {
				return nil, err
			}
		}
		if !slices.Contains(keys, key) {
			keys = append(keys, key)
		}
	}

	return keys, nil
}

func (p *PBAC) resolveLimit(ctx context.Context, place Place, actor Target, ref RoleRef) (Key, error) {
	if place.global {
		return Key{}, &InvalidRoleLimitError{Reason: "global roles cannot have an inheritance limit"}
	}
	if ref != nil {
		name, key, _ := ref.roleRef()
		if name != "" || !key.IsZero() {
			holder := In(&actor)
			if err := holder.valid(); err != nil {
				return Key{}, err
			}
			role, err := p.resolve(ctx, holder, ref)

			return role.ID, err
		}
	}

	return Key{}, &InvalidRoleLimitError{Reason: "the inheritance limit must name a role of the holder"}
}

// assignment is the assignment table's rows of actor.
func (p *PBAC) assignment(actor Target) *db.Query {
	return db.Table(p.config.Tables.ModelHasRoles).
		WhereEq("model_type", actor.Type).
		WhereEq(p.config.Columns.ModelMorphKey, actor.Key.bind())
}

// assign adds the assignments actor doesn't have yet. The holder's lock keeps
// another change from adding the same one in between.
func (p *PBAC) assign(ctx context.Context, _ Place, actor Target, keys []assignmentKey) error {
	if len(keys) == 0 {
		return nil
	}
	role := p.config.Columns.RolePivotKey
	values := make([]any, len(keys))
	for i, key := range keys {
		values[i] = key.Role.bind()
	}
	held, err := p.assignmentKeys(ctx, p.assignment(actor).WhereIn(role, values))
	if err != nil {
		return err
	}

	return p.insertAssignments(ctx, actor, keys, held)
}

func (p *PBAC) assignmentKeys(ctx context.Context, query *db.Query) ([]assignmentKey, error) {
	// A locking read sees the last replacement even in an older MySQL snapshot.
	return query.LockForUpdate().
		Select(p.config.Columns.RolePivotKey+" as role_key", assignmentLimit).
		Get[assignmentKey](ctx)
}

func (p *PBAC) insertAssignments(ctx context.Context, actor Target, keys, held []assignmentKey) error {
	columns := p.config.Columns
	var rows []db.Values
	for _, key := range keys {
		if !slices.Contains(held, key) {
			rows = append(rows, db.Values{
				columns.RolePivotKey:  key.Role.bind(),
				"model_type":          actor.Type,
				columns.ModelMorphKey: actor.Key.bind(),
				assignmentLimit:       key.Limit.bind(),
			})
		}
	}
	if len(rows) == 0 {
		return nil
	}

	return db.Table(p.config.Tables.ModelHasRoles).Insert(ctx, rows...)
}

func (p *PBAC) remove(ctx context.Context, _ Place, actor Target, keys []assignmentKey) error {
	if len(keys) == 0 {
		return nil
	}
	role := p.config.Columns.RolePivotKey
	_, err := p.assignment(actor).WhereGroup(func(q *db.Query) *db.Query {
		var unrestricted []any
		for _, key := range keys {
			if key.Limit.IsZero() {
				unrestricted = append(unrestricted, key.Role.bind())

				continue
			}
			q = q.OrWhereGroup(func(q *db.Query) *db.Query {
				return q.WhereEq(role, key.Role.bind()).WhereEq(assignmentLimit, key.Limit.bind())
			})
		}
		if len(unrestricted) > 0 {
			q = q.OrWhereGroup(func(q *db.Query) *db.Query { return q.WhereIn(role, unrestricted) })
		}

		return q
	}).Delete(ctx)

	return err
}

func (p *PBAC) sync(ctx context.Context, place Place, actor Target, keys []assignmentKey) error {
	role := p.config.Columns.RolePivotKey
	inContext := inPlace(db.Table(p.config.Tables.Roles).Select("id"), place, "")
	held, err := p.assignmentKeys(ctx, p.assignment(actor).WhereIn(role, inContext))
	if err != nil {
		return err
	}
	for _, current := range held {
		if slices.Contains(keys, current) {
			continue
		}
		query := matching(p.assignment(actor), db.Values{role: current.Role.bind(), assignmentLimit: current.Limit.bind()})
		if _, err := query.Delete(ctx); err != nil {
			return err
		}
	}

	return p.insertAssignments(ctx, actor, keys, held)
}
