package pbac

import (
	"context"
	"slices"

	"go.laravel.com/db"
)

// assignedRoles is actor's direct assignments joined to their roles, in any place.
func (p *PBAC) assignedRoles(actor Target) *db.Query {
	s := p.config.Schema
	query := db.Table(s.Tables.ModelHasRoles+" as model_roles").
		Join(s.Tables.Roles+" as roles", "model_roles."+s.Columns.RolePivotKey, "=", "roles.id")

	return whereHolder(query, "model_roles.", s.Columns.ModelMorphKey, actor)
}

func (p *PBAC) roleGrants(roles *db.Query) *db.Query {
	s := p.config.Schema

	return roles.Join(s.Tables.RoleHasPermissions+" as role_permissions", "roles.id", "=", "role_permissions."+s.Columns.RolePivotKey)
}

func (p *PBAC) untargeted(q *db.Query) *db.Query {
	return q.WhereNull("role_permissions.target_type").
		WhereNull("role_permissions." + p.config.Columns.TargetMorphKey)
}

// grantsFor loads the candidates once for a check or batch. Contexts are
// matched as a Go set so even large scopes need a bounded SQL expression.
func (p *PBAC) grantsFor(ctx context.Context, actor Target, permission Permission, scopes []Target, allScopes bool, target *Target, matchTarget bool) ([]roleAssignment, bool, error) {
	if !p.usableHolder(ctx, actor) {
		return nil, false, nil
	}
	columns := p.config.Columns
	query := p.roleGrants(p.effectiveRoles(actor, allScopes || len(scopes) > 0)).
		WhereEq("role_permissions."+columns.PermissionPivotKey, permission.ID.bind()).
		Select("role_permissions.condition", "role_permissions.target_type", "role_permissions."+columns.TargetMorphKey+" as target_key").
		OrderBy("roles.id").OrderBy("sources.inherited").OrderBy("sources.holder_type").OrderBy("sources.holder_key")
	if matchTarget {
		query = query.WhereGroup(func(q *db.Query) *db.Query {
			q = q.WhereGroup(p.untargeted)
			if target != nil && target.identified() && fitsMorphKey(ctx, target.Key, p.config.Keys.TargetMorph) {
				q = q.OrWhereGroup(func(q *db.Query) *db.Query {
					d := db.From(ctx).Dialect()
					key := "role_permissions." + columns.TargetMorphKey
					return q.WhereEq("role_permissions.target_type", target.Type).
						WhereEq(key, target.Key.bind()).
						WhereRaw(exactText(d, "role_permissions.target_type")+" = ?", target.Type).
						WhereRaw(keyText(d, key)+" = ?", target.Key.String())
				})
			}

			return q
		})
	}
	rows, err := selectAssignments(ctx, query)
	if err != nil {
		return nil, false, err
	}

	rows = scopedAssignments(rows, scopes, allScopes)
	rows = slices.DeleteFunc(rows, func(row roleAssignment) bool {
		if row.TargetType == nil {
			return !row.TargetKey.IsZero()
		}

		return *row.TargetType == "" || !fitsMorphKey(ctx, row.TargetKey, p.config.Keys.TargetMorph)
	})

	return p.liveAssignments(ctx, rows)
}

func scopedAssignments(rows []roleAssignment, scopes []Target, allScopes bool) []roleAssignment {
	allowed := make(map[morphIdentity]bool, len(scopes))
	for _, scope := range scopes {
		allowed[scope.identity()] = true
	}

	return slices.DeleteFunc(rows, func(row roleAssignment) bool {
		if row.ContextType == "" || row.ContextID == "" {
			return row.ContextType != "" || row.ContextID != ""
		}

		return !allScopes && !allowed[morphIdentity{row.ContextType, row.ContextID}]
	})
}

func (p *PBAC) usableHolder(ctx context.Context, actor Target) bool {
	return actor.identified() && p.holderMatches(ctx, actor) && fitsMorphKey(ctx, actor.Key, p.config.Keys.ModelMorph)
}

// grantsByTarget preserves query order when a record matches both a broad
// grant and a targeted grant.
type grantsByTarget struct {
	rows    []roleAssignment
	broad   []int
	targets map[morphIdentity][]int
}

func indexGrants(rows []roleAssignment) grantsByTarget {
	grants := grantsByTarget{rows: rows, targets: make(map[morphIdentity][]int)}
	for i, row := range rows {
		if row.TargetType == nil {
			grants.broad = append(grants.broad, i)
		} else {
			key := morphIdentity{*row.TargetType, row.TargetKey.String()}
			grants.targets[key] = append(grants.targets[key], i)
		}
	}

	return grants
}

// grantingRole is the shared grant evaluation for single and batch checks.
func (p *PBAC) grantingRole(ctx context.Context, grants grantsByTarget, actor Target, permission Permission, target *Target, contexts []Target) *roleAssignment {
	var specific []int
	if target != nil && target.identified() {
		specific = grants.targets[target.identity()]
	}
	broad := grants.broad
	for len(broad) > 0 || len(specific) > 0 {
		var i int
		if len(specific) == 0 || len(broad) > 0 && broad[0] < specific[0] {
			i, broad = broad[0], broad[1:]
		} else {
			i, specific = specific[0], specific[1:]
		}
		row := &grants.rows[i]
		if scope, contextual := row.Place().Context(); contextual {
			if _, found := slices.BinarySearchFunc(contexts, scope, compareTargets); !found {
				continue
			}
		}
		if row.Condition == nil || p.conditionAllows(ctx, *row.Condition, actor.record, permission, target) {
			return row
		}
	}

	return nil
}

// untargetedPermissionNames returns sorted names of unconditional grants for
// every model from the actor's roles that count in the active contexts.
func (p *PBAC) untargetedPermissionNames(ctx context.Context, actor Target) ([]string, error) {
	ctx = p.storage(ctx)
	names := []string{}
	if !p.usableHolder(ctx, actor) {
		return names, nil
	}
	s := p.config.Schema
	query := p.roleGrants(p.effectiveRoles(actor, len(activeContexts(ctx)) > 0)).
		Join(s.Tables.Permissions+" as permissions", "role_permissions."+s.Columns.PermissionPivotKey, "=", "permissions.id").
		WhereNull("role_permissions.condition").
		WhereNotNull("permissions.name").
		Select("permissions.name as permission_name")

	rows, err := selectAssignments(ctx, p.untargeted(query))
	if err != nil {
		return nil, err
	}
	rows, _, err = p.liveAssignments(ctx, scopedAssignments(rows, activeContexts(ctx), false))
	if err != nil {
		return nil, err
	}
	for _, row := range rows {
		if row.PermissionName != "" {
			names = append(names, row.PermissionName)
		}
	}
	slices.Sort(names)

	return slices.Compact(names), nil
}

// roleList returns directly assigned roles, one entry per role even when
// several assignments have different limits.
func (p *PBAC) roleList(ctx context.Context, actor Target) ([]Role, error) {
	ctx = p.storage(ctx)
	if !p.usableHolder(ctx, actor) {
		return []Role{}, nil
	}
	roles, err := roleColumns(p.assignedRoles(actor), "roles.").Distinct().OrderBy("roles.name").OrderBy("roles.id").Get[Role](db.Writer(ctx))
	if roles == nil && err == nil {
		roles = []Role{}
	}
	for i := range roles {
		roles[i].origin = db.From(db.Writer(ctx)).Pool()
	}

	return roles, err
}
