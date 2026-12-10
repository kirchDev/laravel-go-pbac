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

func (p *PBAC) roleGrants(roles *db.Query) *db.Query {
	s := p.config.Schema

	return roles.Join(s.Tables.RoleHasPermissions+" as role_permissions", "roles.id", "=", "role_permissions."+s.Columns.RolePivotKey)
}

// untargeted limits grants to those for every model.
func (p *PBAC) untargeted(q *db.Query) *db.Query {
	return q.WhereNull("role_permissions.target_type").
		WhereNull("role_permissions." + p.config.Columns.TargetMorphKey)
}

// grantingRole returns the first matching live assignment and whether any
// matching candidate depends on inheritance, including a dead holder.
func (p *PBAC) grantingRole(ctx context.Context, actor Target, permission Key, target *Target, contexts []Target) (*roleAssignment, bool, error) {
	columns := p.config.Columns

	query := p.roleGrants(p.effectiveRoles(actor, contexts)).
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

	query = query.OrderBy("roles.id").OrderBy("sources.inherited").OrderBy("sources.holder_type").OrderBy("sources.holder_key")
	if len(contexts) == 0 {
		query = query.Limit(1)
	}
	roles, inherited, err := liveAssignments(ctx, query)
	if err != nil || len(roles) == 0 {
		return nil, inherited, err
	}

	return &roles[0], inherited, nil
}

// untargetedPermissionNames returns the names of the permissions actor's
// roles that count in the active contexts grant for every model, sorted.
func (p *PBAC) untargetedPermissionNames(ctx context.Context, actor Target) ([]string, error) {
	s := p.config.Schema
	query := p.roleGrants(p.effectiveRoles(actor, activeContexts(ctx))).
		Join(s.Tables.Permissions+" as permissions", "role_permissions."+s.Columns.PermissionPivotKey, "=", "permissions.id").
		WhereNotNull("permissions.name").
		WhereNe("permissions.name", "").
		Select("permissions.name as permission_name").
		OrderBy("permissions.name")

	assignments, _, err := liveAssignments(ctx, p.untargeted(query))
	names := []string{}
	seen := make(map[string]bool)
	for _, assignment := range assignments {
		if !seen[assignment.PermissionName] {
			seen[assignment.PermissionName] = true
			names = append(names, assignment.PermissionName)
		}
	}

	return names, err
}

// roleList returns directly assigned roles, one entry per role even when
// several assignments have different limits.
func (p *PBAC) roleList(ctx context.Context, actor Target) ([]Role, error) {
	roles, err := roleColumns(p.assignedRoles(actor), "roles.").Distinct().OrderBy("roles.name").OrderBy("roles.id").Get[Role](ctx)
	if roles == nil {
		roles = []Role{}
	}

	return roles, err
}
