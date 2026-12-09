package pbac

import (
	"context"

	"go.laravel.com/db"
)

// assignedRoles is actor's role assignments joined to their roles, in any
// place.
func (p *PBAC) assignedRoles(actor Target) *db.Query {
	s := p.config.Schema

	return db.Table(s.Tables.ModelHasRoles+" as model_roles").
		Join(s.Tables.Roles+" as roles", "model_roles."+s.Columns.RolePivotKey, "=", "roles.id").
		WhereEq("model_roles.model_type", actor.Type).
		WhereEq("model_roles."+s.Columns.ModelMorphKey, actor.Key.bind())
}

// actorRoles is [PBAC.assignedRoles], limited to the roles that count: the
// global ones, plus those of contexts.
func (p *PBAC) actorRoles(actor Target, contexts []Target) *db.Query {
	return p.assignedRoles(actor).WhereGroup(func(q *db.Query) *db.Query {
		q = q.WhereNull("roles.context_type")
		for _, c := range contexts {
			q = q.OrWhereGroup(func(q *db.Query) *db.Query {
				return q.WhereEq("roles.context_type", c.Type).WhereEq("roles.context_id", c.Key.String())
			})
		}

		return q
	})
}

// actorGrants is [PBAC.actorRoles] joined to the grants of those roles.
func (p *PBAC) actorGrants(actor Target, contexts []Target) *db.Query {
	s := p.config.Schema

	return p.actorRoles(actor, contexts).
		Join(s.Tables.RoleHasPermissions+" as role_permissions", "roles.id", "=", "role_permissions."+s.Columns.RolePivotKey)
}

// untargeted limits grants to those for every model.
func (p *PBAC) untargeted(q *db.Query) *db.Query {
	return q.WhereNull("role_permissions.target_type").
		WhereNull("role_permissions." + p.config.Columns.TargetMorphKey)
}

// grantingRole returns the role through which actor has permission, for every
// model or for target: the first, by role id, of actor's roles that count and
// grant it, or nil when none does. It is the one query every check comes down
// to.
func (p *PBAC) grantingRole(ctx context.Context, actor Target, permission Key, target *Target, contexts []Target) (*Role, error) {
	columns := p.config.Columns

	query := p.actorGrants(actor, contexts).
		WhereEq("role_permissions."+columns.PermissionPivotKey, permission.bind()).
		WhereGroup(func(q *db.Query) *db.Query {
			q = q.WhereGroup(p.untargeted)
			if target != nil {
				q = q.OrWhereGroup(func(q *db.Query) *db.Query {
					return q.WhereEq("role_permissions.target_type", target.Type).
						WhereEq("role_permissions."+columns.TargetMorphKey, target.Key.bind())
				})
			}

			return q
		})

	roles, err := roleColumns(query, "roles.").OrderBy("roles.id").Limit(1).Get[Role](ctx)
	if err != nil || len(roles) == 0 {
		return nil, err
	}

	return &roles[0], nil
}

// untargetedPermissionNames returns the names of the permissions actor's
// roles that count in the active contexts grant for every model, sorted.
func (p *PBAC) untargetedPermissionNames(ctx context.Context, actor Target) ([]string, error) {
	s := p.config.Schema
	query := p.actorGrants(actor, activeContexts(ctx)).
		Join(s.Tables.Permissions+" as permissions", "role_permissions."+s.Columns.PermissionPivotKey, "=", "permissions.id").
		WhereNotNull("permissions.name").
		WhereNe("permissions.name", "").
		Select("permissions.name").
		Distinct().
		OrderBy("permissions.name")

	names, err := p.untargeted(query).Pluck[string](ctx, "permissions.name")
	if names == nil {
		names = []string{}
	}

	return names, err
}

// roleList returns every role assigned to actor, in any place, ordered by
// name.
func (p *PBAC) roleList(ctx context.Context, actor Target) ([]Role, error) {
	roles, err := roleColumns(p.assignedRoles(actor), "roles.").OrderBy("roles.name").OrderBy("roles.id").Get[Role](ctx)
	if roles == nil {
		roles = []Role{}
	}

	return roles, err
}
