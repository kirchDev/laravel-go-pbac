package pbac

import (
	"context"
	"errors"

	"go.laravel.com/date"
	"go.laravel.com/db"
)

// Role is a role. It is global, or it belongs to exactly one context, which
// is fixed when the role is created.
type Role struct {
	ID   Key    `db:"id" json:"id"`
	Name string `db:"name" json:"name"`
	// ContextType and ContextID are the morph type and the key, as text, of
	// the context the role belongs to. Both are empty for a global role.
	ContextType string `db:"context_type" json:"context_type"`
	ContextID   string `db:"context_id" json:"context_id"`
}

// Place returns where the role lives: [Global], or the context it belongs to.
func (r Role) Place() Place {
	if r.ContextType == "" {
		return Global()
	}

	return Place{context: Target{Type: r.ContextType, Key: TextKey(r.ContextID)}}
}

// Permission is a permission, which a role is granted for every model or
// for one target model.
type Permission struct {
	ID   Key    `db:"id" json:"id"`
	Name string `db:"name" json:"name"`
}

// insert adds row to table with timestamps and returns the new row's key: the
// generated UUID or ULID, or the key the database assigned.
func (p *PBAC) insert(ctx context.Context, table string, row db.Values) (Key, error) {
	now := date.Now(ctx)
	row["created_at"], row["updated_at"] = now, now

	return p.insertRow(ctx, db.Table(table), row)
}

func (p *PBAC) insertRow(ctx context.Context, table *db.Query, row db.Values) (Key, error) {
	if key := generateKey(p.config.Keys.Primary); !key.IsZero() {
		row["id"] = key.bind()

		return key, table.Insert(ctx, row)
	}

	id, err := table.InsertGetID(ctx, row)

	return IntKey(id), err
}

// FindPermission returns the permission named name, or nil when there is
// none. Within a unit of work, a name is looked up once.
func FindPermission(ctx context.Context, name string) (*Permission, error) {
	return From(ctx).findPermission(ctx, name)
}

func (p *PBAC) findPermission(ctx context.Context, name string) (*Permission, error) {
	// Inside a transaction another check's answer may predate a write the
	// transaction has made or is about to undo, so nothing is remembered.
	remember := !db.InTransaction(ctx)
	var s *store
	var key lookupKey
	var revision uint64
	if remember {
		s = storeOf(ctx)
		key = lookupKey{db.From(ctx).Pool(), name}
		permission, ok, readAt := s.permission(key)
		if ok {
			return permission, nil
		}
		revision = readAt
	}

	permissions, err := db.Table(p.config.Tables.Permissions).
		On(db.Writer(ctx)).
		Select("id", "name").
		WhereEq("name", name).
		Limit(1).
		Get[Permission](ctx)
	if err != nil {
		return nil, err
	}

	var permission *Permission
	if len(permissions) > 0 {
		permission = &permissions[0]
	}
	if remember {
		s.rememberPermission(key, permission, revision)
	}

	return permission, nil
}

// FindOrCreatePermission returns the permission named name, creating it when
// there is none.
func FindOrCreatePermission(ctx context.Context, name string) (Permission, error) {
	return From(ctx).findOrCreatePermission(ctx, name)
}

func (p *PBAC) findOrCreatePermission(ctx context.Context, name string) (Permission, error) {
	if permission, err := p.findPermission(ctx, name); err != nil || permission != nil {
		return deref(permission), err
	}

	id, err := p.insert(ctx, p.config.Tables.Permissions, db.Values{"name": name})
	ForgetCached(ctx)
	if db.IsUniqueViolation(err) {
		// Another request created it in the meantime.
		permission, err := p.findPermission(ctx, name)

		return deref(permission), err
	}

	return Permission{ID: id, Name: name}, err
}

// Delete deletes the permission, and with it every grant of it.
func (permission Permission) Delete(ctx context.Context) error {
	p := From(ctx)
	_, err := db.Table(p.config.Tables.Permissions).WhereEq("id", permission.ID.bind()).Delete(ctx)
	ForgetCached(ctx)

	return err
}

func deref[T any](v *T) T {
	if v == nil {
		var zero T

		return zero
	}

	return *v
}

// roles is the query for roles, reading the columns a [Role] holds.
func (p *PBAC) roles() *db.Query {
	return roleColumns(db.Table(p.config.Tables.Roles), "")
}

// roleColumns selects the columns a [Role] reads, from a table whose columns
// prefix names. A global role's NULL context reads as empty text.
func roleColumns(q *db.Query, prefix string) *db.Query {
	return q.Select(prefix+"id", prefix+"name").
		SelectRaw("COALESCE(" + prefix + "context_type, '') AS context_type").
		SelectRaw("COALESCE(" + prefix + "context_id, '') AS context_id")
}

// inPlace limits q to the roles of place, from a table whose columns prefix
// names.
func inPlace(q *db.Query, place Place, prefix string) *db.Query {
	if place.global {
		return q.WhereNull(prefix + "context_type").WhereNull(prefix + "context_id")
	}

	return q.WhereEq(prefix+"context_type", place.context.Type).
		WhereEq(prefix+"context_id", place.context.Key.String())
}

// findRole returns the role named name in place, or nil when there is none.
func (p *PBAC) findRole(ctx context.Context, name string, place Place) (*Role, error) {
	roles, err := inPlace(p.roles().WhereEq("name", name), place, "").Limit(1).Get[Role](ctx)
	if err != nil || len(roles) == 0 {
		return nil, err
	}

	return &roles[0], nil
}

// FindOrCreateRole returns the global role named name, creating it when there
// is none.
func FindOrCreateRole(ctx context.Context, name string) (Role, error) {
	return From(ctx).findOrCreateRole(ctx, name, Global())
}

// FindOrCreateRoleIn returns the role named name in place, creating it when
// there is none. A role's name is unique within its place: a context and the
// global roles can each have a role of the same name.
func FindOrCreateRoleIn(ctx context.Context, place Place, name string) (Role, error) {
	if err := place.valid(); err != nil {
		return Role{}, err
	}

	return From(ctx).findOrCreateRole(ctx, name, place)
}

func (p *PBAC) findOrCreateRole(ctx context.Context, name string, place Place) (Role, error) {
	if role, err := p.findRole(ctx, name, place); err != nil || role != nil {
		return deref(role), err
	}

	created := Role{Name: name}
	row := db.Values{"name": name, "context_type": nil, "context_id": nil}
	if !place.global {
		created.ContextType, created.ContextID = place.context.Type, place.context.Key.String()
		row["context_type"], row["context_id"] = created.ContextType, created.ContextID
	}
	var err error
	created.ID, err = p.insert(ctx, p.config.Tables.Roles, row)
	ForgetCached(ctx)
	if db.IsUniqueViolation(err) {
		// Another request created it in the meantime.
		role, err := p.findRole(ctx, name, place)

		return deref(role), err
	}

	return created, err
}

// RoleRef names a role within the place a call works in: a [Role] itself,
// [Named] or [RoleKey]. A role of another place is not found, whichever way
// it is named.
type RoleRef interface {
	roleRef() (name string, key Key)
}

func (r Role) roleRef() (string, Key) { return r.Name, r.ID }

type named string

// Named names a role by its name.
func Named(name string) RoleRef { return named(name) }

func (n named) roleRef() (string, Key) { return string(n), Key{} }

type roleKey struct {
	key Key
}

// RoleKey names a role by its key, as [KeyOf] accepts it.
func RoleKey(key any) RoleRef { return roleKey{key: mustKey(key)} }

func (r roleKey) roleRef() (string, Key) { return "", r.key }

type restrictedRole struct {
	RoleRef
	limit RoleRef
}

// OnlyForRole limits inheritance of role to members who hold limit in the
// holder's own context. Pass it to AssignRole, RemoveRole or SyncRoles and
// their In variants. The holder itself can still use the assigned role.
func OnlyForRole(role, limit RoleRef) RoleRef {
	return restrictedRole{RoleRef: role, limit: limit}
}

// resolve returns the role ref names in place. A [Role] and a [RoleKey] are
// read again by their key, so a role of another place, or one that is gone,
// is not found.
func (p *PBAC) resolve(ctx context.Context, place Place, ref RoleRef) (Role, error) {
	name, key := ref.roleRef()
	query := p.roles().WhereEq("name", name)
	if !key.IsZero() {
		query = p.roles().WhereEq("id", key.bind())
		if name == "" {
			name = key.String()
		}
	}

	roles, err := inPlace(query, place, "").Limit(1).Get[Role](ctx)
	if err != nil {
		return Role{}, err
	}
	if len(roles) == 0 {
		return Role{}, &RoleNotFoundError{Name: name, Scope: place.String()}
	}

	return roles[0], nil
}

// FindRole returns the role ref names in the one active context. With no
// active context or several it returns a [*PlaceRequiredError]; [FindRoleIn]
// names the place.
func FindRole(ctx context.Context, ref RoleRef) (Role, error) {
	place, err := activePlace(ctx)
	if err != nil {
		return Role{}, err
	}

	return From(ctx).resolve(ctx, place, ref)
}

// FindRoleIn returns the role ref names in place.
func FindRoleIn(ctx context.Context, place Place, ref RoleRef) (Role, error) {
	if err := place.valid(); err != nil {
		return Role{}, err
	}

	return From(ctx).resolve(ctx, place, ref)
}

// isLookupFailure reports whether err only says that a role doesn't exist in
// the place it was looked up in, or that the call named no place.
func isLookupFailure(err error) bool {
	var notFound *RoleNotFoundError
	var noPlace *PlaceRequiredError

	return errors.As(err, &notFound) || errors.As(err, &noPlace)
}

// grant is the grant table's row for permission, for every model or only for
// target.
func (p *PBAC) grant(role Role, permission Permission, target *Target) *db.Query {
	columns := p.config.Columns
	q := db.Table(p.config.Tables.RoleHasPermissions).
		WhereEq(columns.RolePivotKey, role.ID.bind()).
		WhereEq(columns.PermissionPivotKey, permission.ID.bind())
	if target == nil {
		return q.WhereNull("target_type").WhereNull(columns.TargetMorphKey)
	}

	return q.WhereEq("target_type", target.Type).WhereEq(columns.TargetMorphKey, target.Key.bind())
}

// GivePermissionTo grants permission to the role, for every model or only for
// target. It creates the permission when none has that name, and granting it
// again changes nothing.
func (r Role) GivePermissionTo(ctx context.Context, permission string, target ...Target) error {
	p := From(ctx)
	found, err := p.findOrCreatePermission(ctx, permission)
	if err != nil {
		return err
	}

	t := first(target)
	exists, err := p.grant(r, found, t).Exists(ctx)
	if err != nil || exists {
		return err
	}

	columns := p.config.Columns
	row := db.Values{
		columns.RolePivotKey:       r.ID.bind(),
		columns.PermissionPivotKey: found.ID.bind(),
		"target_type":              nil,
		columns.TargetMorphKey:     nil,
	}
	if t != nil {
		row["target_type"], row[columns.TargetMorphKey] = t.Type, t.Key.bind()
	}
	err = db.Table(p.config.Tables.RoleHasPermissions).Insert(ctx, row)
	ForgetCached(ctx)
	if db.IsUniqueViolation(err) {
		return nil
	}

	return err
}

// RevokePermissionTo revokes the grant that [Role.GivePermissionTo] made with
// the same arguments. Revoking a grant the role doesn't have changes nothing.
func (r Role) RevokePermissionTo(ctx context.Context, permission string, target ...Target) error {
	p := From(ctx)
	found, err := p.findPermission(ctx, permission)
	if err != nil || found == nil {
		return err
	}

	_, err = p.grant(r, *found, first(target)).Delete(ctx)
	ForgetCached(ctx)

	return err
}

// HasPermissionTo reports whether the role has exactly this grant. A grant
// for every model doesn't count for a target here; the checks, such as
// [Allows], are what combine them.
func (r Role) HasPermissionTo(ctx context.Context, permission string, target ...Target) (bool, error) {
	p := From(ctx)
	found, err := p.findPermission(ctx, permission)
	if err != nil || found == nil {
		return false, err
	}

	return p.grant(r, *found, first(target)).Exists(ctx)
}

// Delete deletes the role, and with it its grants and its assignments.
func (r Role) Delete(ctx context.Context) error {
	p := From(ctx)
	_, err := db.Table(p.config.Tables.Roles).WhereEq("id", r.ID.bind()).Delete(ctx)
	ForgetCached(ctx)

	return err
}
