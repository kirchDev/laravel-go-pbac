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

// grantingRole returns the first matching live assignment and whether a
// candidate depends on inheritance or a condition.
func (p *PBAC) grantingRole(ctx context.Context, actor Target, permission Permission, target *Target, contexts []Target) (*roleAssignment, bool, error) {
	columns := p.config.Columns

	query := p.roleGrants(p.effectiveRoles(actor, contexts)).
		WhereEq("role_permissions."+columns.PermissionPivotKey, permission.ID.bind()).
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

	query = query.Select("role_permissions.condition").
		OrderBy("roles.id").OrderBy("sources.inherited").OrderBy("sources.holder_type").OrderBy("sources.holder_key")
	roles, inherited, err := liveAssignments(ctx, query)
	if err != nil {
		return nil, inherited, err
	}

	dynamic := inherited
	for _, role := range roles {
		dynamic = dynamic || role.Condition != nil
	}
	for _, role := range roles {
		if role.Condition == nil || p.conditionAllows(ctx, *role.Condition, actor.record, permission, target) {
			return &role, dynamic, nil
		}
	}

	return nil, dynamic, nil
}

// untargetedPermissionNames returns sorted names of unconditional grants for
// every model from the actor's roles that count in the active contexts.
func (p *PBAC) untargetedPermissionNames(ctx context.Context, actor Target) ([]string, error) {
	s := p.config.Schema
	query := p.roleGrants(p.effectiveRoles(actor, activeContexts(ctx))).
		Join(s.Tables.Permissions+" as permissions", "role_permissions."+s.Columns.PermissionPivotKey, "=", "permissions.id").
		WhereNull("role_permissions.condition").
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
