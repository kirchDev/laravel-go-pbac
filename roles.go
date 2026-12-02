package pbac

import (
	"context"
	"errors"

	"go.laravel.com/date"
	"go.laravel.com/db"
)

// Role is a role. OrganisationID is the zero Key for a global role, and
// always while organisations are disabled.
type Role struct {
	ID             Key    `db:"id" json:"id"`
	OrganisationID Key    `db:"organisation_id" json:"organisation_id"`
	Name           string `db:"name" json:"name"`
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

	if key := generateKey(p.config.Keys.Primary); !key.IsZero() {
		row["id"] = key.bind()

		return key, db.Table(table).Insert(ctx, row)
	}

	id, err := db.Table(table).InsertGetID(ctx, row)

	return IntKey(id), err
}

// FindPermission returns the permission named name, or nil when there is
// none. Within a unit of work, a name is looked up once.
func FindPermission(ctx context.Context, name string) (*Permission, error) {
	return From(ctx).findPermission(ctx, name)
}

func (p *PBAC) findPermission(ctx context.Context, name string) (*Permission, error) {
	s := storeOf(ctx)
	if permission, ok := s.permission(name); ok {
		return permission, nil
	}

	permissions, err := db.Table(p.config.Tables.Permissions).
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
	s.rememberPermission(name, permission)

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
	return db.Table(p.config.Tables.Roles).Select(p.roleColumns("")...)
}

// inScope limits q to roles in organisation, or to global roles for the
// zero Key. While organisations are disabled, every role is in scope.
func (p *PBAC) inScope(q *db.Query, organisation Key) *db.Query {
	if !p.config.OrganisationEnabled {
		return q
	}
	column := p.config.Columns.OrganisationForeignKey
	if organisation.IsZero() {
		return q.WhereNull(column)
	}

	return q.WhereEq(column, organisation.bind())
}

// findRole returns the role named name in organisation, the global one for
// the zero Key, or nil when there is none.
func (p *PBAC) findRole(ctx context.Context, name string, organisation Key) (*Role, error) {
	roles, err := p.inScope(p.roles().WhereEq("name", name), organisation).Limit(1).Get[Role](ctx)
	if err != nil || len(roles) == 0 {
		return nil, err
	}

	return &roles[0], nil
}

// FindOrCreateRole returns the global role named name, creating it when there
// is none.
func FindOrCreateRole(ctx context.Context, name string) (Role, error) {
	return From(ctx).findOrCreateRole(ctx, name, Key{})
}

// FindOrCreateOrganisationRole returns the role named name that belongs to
// organisation, creating it when there is none. organisation is the
// organisation's key, as [KeyOf] accepts it. While organisations are
// disabled, it ignores organisation and works like [FindOrCreateRole].
func FindOrCreateOrganisationRole(ctx context.Context, organisation any, name string) (Role, error) {
	key, err := KeyOf(organisation)
	if err != nil {
		return Role{}, err
	}

	return From(ctx).findOrCreateRole(ctx, name, key)
}

func (p *PBAC) findOrCreateRole(ctx context.Context, name string, organisation Key) (Role, error) {
	if !p.config.OrganisationEnabled {
		organisation = Key{}
	}
	if role, err := p.findRole(ctx, name, organisation); err != nil || role != nil {
		return deref(role), err
	}

	row := db.Values{"name": name}
	if p.config.OrganisationEnabled {
		row[p.config.Columns.OrganisationForeignKey] = organisation.bind()
	}
	id, err := p.insert(ctx, p.config.Tables.Roles, row)
	ForgetCached(ctx)
	if db.IsUniqueViolation(err) {
		// Another request created it in the meantime.
		role, err := p.findRole(ctx, name, organisation)

		return deref(role), err
	}

	return Role{ID: id, OrganisationID: organisation, Name: name}, err
}

// RoleRef is a role, or a way to look one up: a [Role] itself, or [Named],
// [Global] or [RoleKey].
type RoleRef interface {
	resolve(ctx context.Context, p *PBAC) (Role, error)
}

func (r Role) resolve(context.Context, *PBAC) (Role, error) { return r, nil }

type named string

// Named looks a role up by name in the active organisation.
//
// The lookup never falls back across scopes, so a forgotten organisation
// can't silently pick a global role of the same name: while organisations are
// enabled, it fails with a [*NoActiveOrganisationError] outside
// [WithOrganisation]. [Global] finds a global role.
func Named(name string) RoleRef { return named(name) }

func (n named) resolve(ctx context.Context, p *PBAC) (Role, error) {
	name := string(n)
	var organisation Key
	if p.config.OrganisationEnabled {
		var ok bool
		if organisation, ok = CurrentOrganisation(ctx); !ok {
			return Role{}, &NoActiveOrganisationError{Name: name}
		}
	}

	role, err := p.findRole(ctx, name, organisation)
	if err == nil && role == nil {
		err = p.notFound(name, organisation)
	}

	return deref(role), err
}

type global string

// Global looks up the global role named name, whatever organisation is
// active.
func Global(name string) RoleRef { return global(name) }

func (g global) resolve(ctx context.Context, p *PBAC) (Role, error) {
	role, err := p.findRole(ctx, string(g), Key{})
	if err == nil && role == nil {
		err = p.notFound(string(g), Key{})
	}

	return deref(role), err
}

type roleKey struct {
	key Key
}

// RoleKey looks a role up by its key, as [KeyOf] accepts it, in any
// organisation.
func RoleKey(key any) RoleRef { return roleKey{key: mustKey(key)} }

func (r roleKey) resolve(ctx context.Context, p *PBAC) (Role, error) {
	roles, err := p.roles().WhereEq("id", r.key.bind()).Limit(1).Get[Role](ctx)
	if err != nil {
		return Role{}, err
	}
	if len(roles) == 0 {
		return Role{}, &RoleNotFoundError{Name: r.key.String()}
	}

	return roles[0], nil
}

func (p *PBAC) notFound(name string, organisation Key) error {
	err := &RoleNotFoundError{Name: name}
	if p.config.OrganisationEnabled {
		err.Scope = "global"
		if !organisation.IsZero() {
			err.Scope = organisation.String()
		}
	}

	return err
}

// FindRole returns the role ref names.
func FindRole(ctx context.Context, ref RoleRef) (Role, error) {
	return ref.resolve(ctx, From(ctx))
}

// isLookupFailure reports whether err only says that a role doesn't exist in
// the scope it was looked up in.
func isLookupFailure(err error) bool {
	var notFound *RoleNotFoundError
	var noOrganisation *NoActiveOrganisationError

	return errors.As(err, &notFound) || errors.As(err, &noOrganisation)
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
