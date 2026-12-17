package pbac

import (
	"context"
	"database/sql"
	"errors"
	"fmt"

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

	origin *sql.DB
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

	origin *sql.DB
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
	ctx = p.storage(ctx)
	// Inside a transaction another check's answer may predate a write the
	// transaction has made or is about to undo, so nothing is remembered.
	remember := !db.InTransaction(ctx)
	var s *store
	var key lookupKey
	var revision uint64
	if remember {
		s = storeOf(ctx)
		key = lookupKey{db.From(db.Writer(ctx)).Pool(), name}
		permission, ok, readAt := s.permission(key)
		if ok {
			return clonePermission(permission), nil
		}
		revision = readAt
	}

	permissions, err := db.Table(p.config.Tables.Permissions).
		Select("id", "name").
		WhereEq("name", name).
		WhereRaw(exactText(db.From(ctx).Dialect(), "name")+" = ?", name).
		Limit(1).
		Get[Permission](db.Writer(ctx))
	if err != nil {
		return nil, err
	}

	var permission *Permission
	if len(permissions) > 0 {
		permissions[0].origin = db.From(db.Writer(ctx)).Pool()
		permission = &permissions[0]
	}
	if remember {
		s.rememberPermission(key, clonePermission(permission), revision)
	}

	return permission, nil
}

// FindOrCreatePermission returns the permission named name, creating it when
// there is none.
func FindOrCreatePermission(ctx context.Context, name string) (Permission, error) {
	return From(ctx).findOrCreatePermission(ctx, name)
}

func (p *PBAC) findOrCreatePermission(ctx context.Context, name string) (Permission, error) {
	ctx = p.storage(ctx)
	if permission, err := p.findPermission(ctx, name); err != nil || permission != nil {
		return deref(permission), err
	}

	var id Key
	insert := func(ctx context.Context) error {
		var err error
		id, err = p.insert(ctx, p.config.Tables.Permissions, db.Values{"name": name})
		return err
	}
	var err error
	if db.InTransaction(ctx) {
		err = db.Transaction(ctx, insert)
	} else {
		err = insert(ctx)
	}
	ForgetCached(ctx)
	if db.IsUniqueViolation(err) {
		// Another request created it in the meantime.
		permission, lookupErr := p.findPermission(ctx, name)
		if lookupErr != nil || permission != nil {
			return deref(permission), lookupErr
		}
		// An index using a looser collation can reject a different spelling.
		return Permission{}, err
	}

	return Permission{ID: id, Name: name, origin: db.From(db.Writer(ctx)).Pool()}, err
}

func clonePermission(permission *Permission) *Permission {
	if permission == nil {
		return nil
	}
	copied := *permission
	return &copied
}

// Delete deletes the permission, and with it every grant of it.
func (permission Permission) Delete(ctx context.Context) error {
	p := From(ctx)
	ctx = p.storage(ctx)
	if !matchesStorage(ctx, permission.origin) || !fitsMorphKey(ctx, permission.ID, p.config.Keys.Primary) {
		return &PermissionNotFoundError{Name: permission.Name}
	}
	_, err := p.rowByPrimaryKey(ctx, p.config.Tables.Permissions, permission.ID).Delete(ctx)
	ForgetCached(ctx)

	return err
}

func matchesStorage(ctx context.Context, origin *sql.DB) bool {
	return origin == nil || origin == db.From(db.Writer(ctx)).Pool()
}

// rowByPrimaryKey matches a key already validated against Keys.Primary.
func (p *PBAC) rowByPrimaryKey(ctx context.Context, table string, key Key) *db.Query {
	query := db.Table(table).WhereEq("id", key.bind())
	if p.config.Keys.Primary == KeyID {
		return query
	}
	dialect := db.From(ctx).Dialect()
	column := exactText(dialect, "id")
	switch dialect {
	case db.Postgres:
		column = `CAST("id" AS TEXT) COLLATE "C"`
	case db.MariaDB:
		// Native UUIDs must be rendered as text before comparing their bytes.
		column = "CAST(CAST(" + dialect.Quote("id") + " AS CHAR) AS BINARY)"
	}

	return query.WhereRaw(column+" = ?", key.String())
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
	query := p.roles().WhereEq("name", name).WhereRaw(exactText(db.From(ctx).Dialect(), "name")+" = ?", name)
	roles, err := inPlace(query, place, "").Limit(1).Get[Role](db.Writer(ctx))
	if err != nil || len(roles) == 0 {
		return nil, err
	}
	roles[0].origin = db.From(db.Writer(ctx)).Pool()

	return &roles[0], nil
}

// FindOrCreateRole returns the global role named name, creating it when there
// is none.
func FindOrCreateRole(ctx context.Context, name string) (Role, error) {
	p := From(ctx)

	return p.findOrCreateRole(p.storage(ctx), name, Global())
}

// FindOrCreateRoleIn returns the role named name in place, creating it when
// there is none. A role's name is unique within its place: a context and the
// global roles can each have a role of the same name.
func FindOrCreateRoleIn(ctx context.Context, place Place, name string) (Role, error) {
	if err := place.valid(); err != nil {
		return Role{}, err
	}

	p := From(ctx)

	return p.findOrCreateRole(p.storage(ctx), name, place)
}

func (p *PBAC) findOrCreateRole(ctx context.Context, name string, place Place) (Role, error) {
	if role, err := p.findRole(ctx, name, place); err != nil || role != nil {
		return deref(role), err
	}

	created := Role{Name: name, origin: db.From(db.Writer(ctx)).Pool()}
	row := db.Values{"name": name, "context_type": nil, "context_id": nil}
	if !place.global {
		created.ContextType, created.ContextID = place.context.Type, place.context.Key.String()
		row["context_type"], row["context_id"] = created.ContextType, created.ContextID
	}
	insert := func(ctx context.Context) (Key, error) {
		return p.insert(ctx, p.config.Tables.Roles, row)
	}
	var err error
	if db.InTransaction(ctx) {
		// A savepoint lets PostgreSQL continue after a concurrent insert wins.
		created.ID, err = db.TransactionValue(ctx, insert)
	} else {
		created.ID, err = insert(ctx)
	}
	ForgetCached(ctx)
	if db.IsUniqueViolation(err) {
		// Another request created it in the meantime.
		role, lookupErr := p.findRole(ctx, name, place)
		if lookupErr != nil || role != nil {
			return deref(role), lookupErr
		}
	}
	if err != nil {
		return Role{}, err
	}

	return created, nil
}

// RoleRef names a role within the place a call works in: a [Role] itself,
// [Named] or [RoleKey]. A role of another place is not found, whichever way
// it is named. A [Role] read from another connection is also not found.
type RoleRef interface {
	roleRef() (name string, key Key, origin *sql.DB)
}

func (r Role) roleRef() (string, Key, *sql.DB) { return r.Name, r.ID, r.origin }

type named string

// Named names a role by its name.
func Named(name string) RoleRef { return named(name) }

func (n named) roleRef() (string, Key, *sql.DB) { return string(n), Key{}, nil }

type roleKey struct {
	key Key
}

// RoleKey names a role by its key, as [KeyOf] accepts it.
func RoleKey(key any) RoleRef { return roleKey{key: mustKey(key)} }

func (r roleKey) roleRef() (string, Key, *sql.DB) { return "", r.key, nil }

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
	for restricted, ok := ref.(restrictedRole); ok; restricted, ok = ref.(restrictedRole) {
		ref = restricted.RoleRef
	}
	if ref == nil {
		return Role{}, &RoleNotFoundError{Scope: place.String()}
	}
	name, key, origin := ref.roleRef()
	if _, byName := ref.(named); byName {
		role, err := p.findRole(ctx, name, place)
		if err != nil || role != nil {
			return deref(role), err
		}
	} else {
		if name == "" {
			name = key.String()
		}
		if matchesStorage(ctx, origin) && fitsMorphKey(ctx, key, p.config.Keys.Primary) {
			roles, err := inPlace(p.roles().WhereEq("id", key.bind()), place, "").
				Limit(1).Get[Role](db.Writer(ctx))
			if err != nil {
				return Role{}, err
			}
			if len(roles) != 0 && roles[0].ID.String() == key.String() {
				roles[0].origin = db.From(db.Writer(ctx)).Pool()
				return roles[0], nil
			}
		}
	}

	return Role{}, &RoleNotFoundError{Name: name, Scope: place.String()}
}

// FindRole returns the role ref names in the one active context. With no
// active context or several it returns a [*PlaceRequiredError]; [FindRoleIn]
// names the place.
func FindRole(ctx context.Context, ref RoleRef) (Role, error) {
	place, err := activePlace(ctx)
	if err != nil {
		return Role{}, err
	}

	p := From(ctx)

	return p.resolve(p.storage(ctx), place, ref)
}

// FindRoleIn returns the role ref names in place.
func FindRoleIn(ctx context.Context, place Place, ref RoleRef) (Role, error) {
	if err := place.valid(); err != nil {
		return Role{}, err
	}

	p := From(ctx)

	return p.resolve(p.storage(ctx), place, ref)
}

// isLookupFailure reports whether err only says that a role doesn't exist in
// the place it was looked up in, or that the call named no place.
func isLookupFailure(err error) bool {
	var notFound *RoleNotFoundError
	var noPlace *PlaceRequiredError

	return errors.As(err, &notFound) || errors.As(err, &noPlace)
}

func (p *PBAC) grantKey(role, permission any, target *Target) db.Values {
	columns := p.config.Columns
	key := db.Values{
		columns.RolePivotKey:       role,
		columns.PermissionPivotKey: permission,
		"target_type":              nil,
		columns.TargetMorphKey:     nil,
	}
	if target != nil {
		key["target_type"], key[columns.TargetMorphKey] = target.Type, target.Key.bind()
	}

	return key
}

// GivePermissionTo grants permission to the role unconditionally, for every
// model or only for target. It creates the permission when none has that name.
// To replace a conditional grant, revoke it first.
func (r Role) GivePermissionTo(ctx context.Context, permission string, target ...Target) error {
	return r.givePermissionTo(ctx, permission, nil, first(target))
}

// GivePermissionToWhen grants permission subject to a registered condition,
// for every model or only for target. The same grant and condition can be
// given again. Revoke the grant to change its condition.
func (r Role) GivePermissionToWhen(ctx context.Context, permission, condition string, target ...Target) error {
	if From(ctx).config.Conditions[condition] == nil {
		return &UnknownConditionError{Name: condition}
	}

	return r.givePermissionTo(ctx, permission, &condition, first(target))
}

func (r Role) givePermissionTo(ctx context.Context, permission string, condition *string, target *Target) error {
	p := From(ctx)
	ctx = p.storage(ctx)
	if err := r.validateGrant(ctx, p, target); err != nil {
		return err
	}
	defer ForgetCached(ctx)

	return db.Transaction(ctx, func(ctx context.Context) error {
		found, err := p.findOrCreatePermission(ctx, permission)
		if err != nil {
			return err
		}

		return p.ensureGrant(ctx, r.ID.bind(), found.ID.bind(), condition, target)
	})
}

func (r Role) validateGrant(ctx context.Context, p *PBAC, target *Target) error {
	if !matchesStorage(ctx, r.origin) || !fitsMorphKey(ctx, r.ID, p.config.Keys.Primary) {
		return &RoleNotFoundError{Name: r.Name, Scope: r.Place().String()}
	}
	if target != nil {
		return validateMorph(ctx, *target, p.config.Keys.TargetMorph, "target")
	}

	return nil
}

// ensureGrant runs in a write transaction. Nullable target columns do not
// always enforce uniqueness for broad grants, so writers sharing the schema
// serialize on the role row. SQLite serializes write transactions instead.
func (p *PBAC) ensureGrant(ctx context.Context, role, permission any, condition *string, target *Target) error {
	if err := p.lockGrantRole(ctx, role); err != nil {
		return err
	}

	row := p.grantKey(role, permission, target)
	table := db.Table(p.config.Tables.RoleHasPermissions)
	type storedGrant struct {
		Condition *string `db:"condition"`
	}
	grants, err := matching(table, row).LockForUpdate().Select("condition").Get[storedGrant](ctx)
	if err != nil {
		return err
	}
	for _, grant := range grants {
		if (grant.Condition == nil) != (condition == nil) || deref(grant.Condition) != deref(condition) {
			return &GrantConditionConflictError{Role: fmt.Sprint(role), Permission: fmt.Sprint(permission)}
		}
	}
	if len(grants) != 0 {
		return nil
	}

	row["condition"] = condition

	return table.Insert(ctx, row)
}

func (p *PBAC) lockGrantRole(ctx context.Context, role any) error {
	roles, err := db.Table(p.config.Tables.Roles).WhereEq("id", role).LockForUpdate().Pluck[Key](ctx, "id")
	if err != nil {
		return err
	}
	if len(roles) == 0 || roles[0].String() != fmt.Sprint(role) {
		return &RoleNotFoundError{Name: fmt.Sprint(role)}
	}

	return nil
}

// RevokePermissionTo revokes the grant that [Role.GivePermissionTo] made with
// the same permission and target, regardless of condition. Revoking a grant
// the role doesn't have changes nothing.
func (r Role) RevokePermissionTo(ctx context.Context, permission string, target ...Target) error {
	p := From(ctx)
	ctx = p.storage(ctx)
	at := first(target)
	if err := r.validateGrant(ctx, p, at); err != nil {
		return err
	}
	defer ForgetCached(ctx)

	return db.Transaction(ctx, func(ctx context.Context) error {
		if err := p.lockGrantRole(ctx, r.ID.bind()); err != nil {
			return err
		}
		found, err := p.findPermission(ctx, permission)
		if err != nil || found == nil {
			return err
		}

		_, err = matching(db.Table(p.config.Tables.RoleHasPermissions), p.grantKey(r.ID.bind(), found.ID.bind(), at)).Delete(ctx)

		return err
	})
}

// HasPermissionTo reports whether the role has exactly this grant. A grant
// for every model doesn't count for a target here; the checks, such as
// [Allows], are what combine them. The grant's condition does not affect
// this lookup. A target key that cannot be stored exactly has no grant.
func (r Role) HasPermissionTo(ctx context.Context, permission string, target ...Target) (bool, error) {
	p := From(ctx)
	ctx = p.storage(ctx)
	if !matchesStorage(ctx, r.origin) {
		return false, nil
	}
	at := first(target)
	if err := r.validateGrant(ctx, p, nil); err != nil {
		return false, err
	}
	if at != nil && (at.draft || at.Type == "" || !fitsMorphKey(ctx, at.Key, p.config.Keys.TargetMorph)) {
		return false, nil
	}
	found, err := p.findPermission(ctx, permission)
	if err != nil || found == nil {
		return false, err
	}

	return matching(db.Table(p.config.Tables.RoleHasPermissions), p.grantKey(r.ID.bind(), found.ID.bind(), at)).Exists(db.Writer(ctx))
}

// Delete deletes the role, and with it its grants and its assignments.
func (r Role) Delete(ctx context.Context) error {
	p := From(ctx)
	ctx = p.storage(ctx)
	if err := r.validateGrant(ctx, p, nil); err != nil {
		return err
	}
	_, err := p.rowByPrimaryKey(ctx, p.config.Tables.Roles, r.ID).Delete(ctx)
	ForgetCached(ctx)

	return err
}
