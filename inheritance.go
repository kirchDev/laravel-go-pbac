package pbac

import (
	"context"
	"reflect"
	"slices"

	"go.laravel.com/db"
	"go.laravel.com/schema"
)

type roleAssignment struct {
	Role
	HolderType     string  `db:"holder_type"`
	HolderKey      Key     `db:"holder_key"`
	Inherited      bool    `db:"inherited"`
	PermissionName string  `db:"permission_name"`
	Condition      *string `db:"condition"`
}

// effectiveRoles follows only direct memberships and direct assignments of
// those holders. It leaves liveness to the caller, which needs to know when
// a missing holder could restore access later in the same request.
func (p *PBAC) effectiveRoles(actor Target, contexts []Target) *db.Query {
	s := p.config.Schema
	projection := []string{s.Columns.RolePivotKey + " as role_key", "model_type as holder_type", s.Columns.ModelMorphKey + " as holder_key"}
	sources := p.assignment(actor).Select(projection...).SelectRaw("0 AS inherited")
	if len(contexts) > 0 {
		delegated := db.Table(s.Tables.ModelHasRoles + " as delegated").
			Select(projection...).SelectRaw("1 AS inherited").
			WhereGroup(func(q *db.Query) *db.Query {
				return q.WhereNe("delegated.model_type", actor.Type).
					OrWhereNe("delegated."+s.Columns.ModelMorphKey, actor.Key.bind())
			}).
			WhereGroupOn(func(conn *db.DB, q *db.Query) *db.Query {
				return q.WhereExists(p.directMembership(conn.Dialect(), actor))
			})
		sources = sources.UnionAll(delegated)
	}

	return db.TableSub(sources, "sources").
		Join(s.Tables.Roles+" as roles", "sources.role_key", "=", "roles.id").
		WhereGroup(func(q *db.Query) *db.Query {
			q = q.WhereGroup(func(q *db.Query) *db.Query {
				return q.WhereNull("roles.context_type").WhereEq("sources.inherited", 0)
			})
			for _, c := range contexts {
				q = q.OrWhereGroup(func(q *db.Query) *db.Query {
					return q.WhereEq("roles.context_type", c.Type).WhereEq("roles.context_id", c.Key.String())
				})
			}

			return q
		})
}

func (p *PBAC) directMembership(d db.Dialect, actor Target) *db.Query {
	s := p.config.Schema
	// Context IDs are text even when the holder's key is numeric or a native UUID.
	textType := "TEXT"
	if d == db.MySQL || d == db.MariaDB {
		textType = "CHAR"
	}
	holderKey := d.Quote("delegated." + s.Columns.ModelMorphKey)
	contextID := d.Quote("membership_roles.context_id")

	return db.Table(s.Tables.ModelHasRoles+" as memberships").SelectRaw("1").
		Join(s.Tables.Roles+" as membership_roles", "memberships."+s.Columns.RolePivotKey, "=", "membership_roles.id").
		WhereEq("memberships.model_type", actor.Type).
		WhereEq("memberships."+s.Columns.ModelMorphKey, actor.Key.bind()).
		WhereColumn("membership_roles.context_type", "=", "delegated.model_type").
		WhereRaw(contextID + " = CAST(" + holderKey + " AS " + textType + ")").
		WhereGroup(func(q *db.Query) *db.Query {
			return q.WhereNull("delegated." + assignmentLimit).OrWhereGroup(func(q *db.Query) *db.Query {
				return q.WhereColumn("delegated."+assignmentLimit, "=", "membership_roles.id")
			})
		})
}

func liveAssignments(ctx context.Context, query *db.Query) ([]roleAssignment, bool, error) {
	candidates, err := roleColumns(query, "roles.").
		Select("sources.holder_type", "sources.holder_key", "sources.inherited").Get[roleAssignment](ctx)
	if err != nil {
		return nil, false, err
	}

	inherited := false
	liveHolders := make(map[Target]bool)
	assignments := candidates[:0]
	for _, candidate := range candidates {
		if candidate.Inherited {
			inherited = true
			holder := Target{Type: candidate.HolderType, Key: candidate.HolderKey}
			live, known := liveHolders[holder]
			if !known {
				live, err = holderIsLive(ctx, holder)
				if err != nil {
					return nil, inherited, err
				}
				liveHolders[holder] = live
			}
			if !live {
				continue
			}
		}
		assignments = append(assignments, candidate)
	}

	return assignments, inherited, nil
}

func holderIsLive(ctx context.Context, holder Target) (bool, error) {
	for _, registered := range db.From(ctx).Morphs() {
		typ := reflect.TypeOf(registered)
		if typ == nil {
			continue
		}
		if typ.Kind() == reflect.Pointer {
			typ = typ.Elem()
		}
		if typ.Kind() != reflect.Struct {
			continue
		}
		model := reflect.New(typ).Interface()
		morph := db.ColumnName(typ.Name())
		if named, ok := model.(interface{ MorphName() string }); ok {
			morph = named.MorphName()
		}
		if morph != holder.Type {
			continue
		}

		table := db.TableName(typ.Name())
		if named, ok := model.(interface{ TableName() string }); ok {
			table = named.TableName()
		}
		id, _ := typ.FieldByName("ID")
		for _, field := range db.Fields(typ) {
			if slices.Equal(field.Index, id.Index) {
				return liveRow(ctx, table, field.Column, holder.Key)
			}
		}

		return false, &ConfigError{Setting: "Morphs", Reason: "holder " + morph + " has no mapped ID column"}
	}

	return false, nil
}

func liveRow(ctx context.Context, table, column string, key Key) (bool, error) {
	softDeletes, err := schema.HasColumn(ctx, table, "deleted_at")
	if err != nil {
		return false, err
	}
	row := db.Table(table).WhereEq(column, key.bind())
	if softDeletes {
		row = row.WhereNull("deleted_at")
	}

	return row.Exists(ctx)
}
