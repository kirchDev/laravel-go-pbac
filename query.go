package pbac

import (
	"context"

	"go.laravel.com/db"
)

// assignedRoles is actor's role assignments joined to their roles, in any
// organisation.
func (p *PBAC) assignedRoles(actor Target) *db.Query {
	s := p.config.Schema

	return db.Table(s.Tables.ModelHasRoles+" as model_roles").
		Join(s.Tables.Roles+" as roles", "model_roles."+s.Columns.RolePivotKey, "=", "roles.id").
		WhereEq("model_roles.model_type", actor.Type).
		WhereEq("model_roles."+s.Columns.ModelMorphKey, actor.Key.bind())
}

// actorRoles is [PBAC.assignedRoles], limited to the roles that apply in the
// active organisation: the global roles, plus the organisation's own.
func (p *PBAC) actorRoles(ctx context.Context, actor Target) *db.Query {
	query := p.assignedRoles(actor)
	if !p.config.OrganisationEnabled {
		return query
	}

	column := "roles." + p.config.Columns.OrganisationForeignKey
	organisation, ok := CurrentOrganisation(ctx)

	return query.WhereGroup(func(q *db.Query) *db.Query {
		q = q.WhereNull(column)
		if ok {
			q = q.OrWhereEq(column, organisation.bind())
		}

		return q
	})
}

// actorGrants is [PBAC.actorRoles] joined to the grants of those roles.
func (p *PBAC) actorGrants(ctx context.Context, actor Target) *db.Query {
	s := p.config.Schema

	return p.actorRoles(ctx, actor).
		Join(s.Tables.RoleHasPermissions+" as role_permissions", "roles.id", "=", "role_permissions."+s.Columns.RolePivotKey)
}

// untargeted limits grants to those for every model.
func (p *PBAC) untargeted(q *db.Query) *db.Query {
	return q.WhereNull("role_permissions.target_type").
		WhereNull("role_permissions." + p.config.Columns.TargetMorphKey)
}

// actorHasPermission reports whether one of actor's roles that apply grants
// permission for every model, or for target. It is the one query every check
// comes down to.
func (p *PBAC) actorHasPermission(ctx context.Context, actor Target, permission Key, target *Target) (bool, error) {
	columns := p.config.Columns

	return p.actorGrants(ctx, actor).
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
		}).
		Exists(ctx)
}

// untargetedPermissionNames returns the names of the permissions actor's
// roles that apply grant for every model, sorted.
func (p *PBAC) untargetedPermissionNames(ctx context.Context, actor Target) ([]string, error) {
	s := p.config.Schema
	query := p.actorGrants(ctx, actor).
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

// roleList returns every role assigned to actor, in any organisation,
// ordered by name.
func (p *PBAC) roleList(ctx context.Context, actor Target) ([]Role, error) {
	query := p.assignedRoles(actor).Select(p.roleColumns("roles.")...).OrderBy("roles.name")
	roles, err := query.Get[Role](ctx)
	if roles == nil {
		roles = []Role{}
	}

	return roles, err
}

// roleColumns are the columns a [Role] reads, from a table whose columns
// prefix names.
func (p *PBAC) roleColumns(prefix string) []string {
	columns := []string{prefix + "id", prefix + "name"}
	if p.config.OrganisationEnabled {
		columns = append(columns, prefix+p.config.Columns.OrganisationForeignKey+" as organisation_id")
	}

	return columns
}
