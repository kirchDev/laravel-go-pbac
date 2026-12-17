package pbac

import (
	"context"
	"reflect"
	"slices"

	"go.laravel.com/db"
	"go.laravel.com/model"
	"go.laravel.com/schema"
)

type roleAssignment struct {
	Role
	HolderType     string  `db:"holder_type"`
	HolderKey      Key     `db:"holder_key"`
	Inherited      bool    `db:"inherited"`
	PermissionName string  `db:"permission_name"`
	Condition      *string `db:"condition"`
	TargetType     *string `db:"target_type"`
	TargetKey      Key     `db:"target_key"`
}

type morphIdentity struct{ typ, key string }

func (t Target) identity() morphIdentity {
	return morphIdentity{t.Type, t.Key.String()}
}

func whereHolder(q *db.Query, alias string, column string, holder Target) *db.Query {
	return q.WhereEq(alias+"model_type", holder.Type).
		WhereGroupOn(func(conn *db.DB, q *db.Query) *db.Query {
			return q.WhereRaw(exactText(conn.Dialect(), alias+"model_type")+" = ?", holder.Type).
				WhereEq(alias+column, holder.Key.bind()).
				WhereRaw(keyText(conn.Dialect(), alias+column)+" = ?", holder.Key.String())
		})
}

// effectiveRoles follows only direct memberships and assignments. The caller
// filters by exact context and verifies the liveness of inherited holders.
func (p *PBAC) effectiveRoles(actor Target, contextual bool) *db.Query {
	s := p.config.Schema
	projection := []string{s.Columns.RolePivotKey + " as role_key", "model_type as holder_type", s.Columns.ModelMorphKey + " as holder_key"}
	sources := whereHolder(db.Table(s.Tables.ModelHasRoles), "", s.Columns.ModelMorphKey, actor).
		Select(projection...).SelectRaw("0 AS inherited")
	if contextual && len(p.config.InheritanceHolders) > 0 {
		delegated := db.Table(s.Tables.ModelHasRoles+" as delegated").
			Select(projection...).SelectRaw("1 AS inherited").
			WhereIn("delegated.model_type", p.config.InheritanceHolders).
			WhereGroupOn(func(conn *db.DB, q *db.Query) *db.Query {
				d := conn.Dialect()
				return q.WhereRaw("NOT ("+exactText(d, "delegated.model_type")+" = ? AND "+
					d.Quote("delegated."+s.Columns.ModelMorphKey)+" = ?)", actor.Type, actor.Key.bind()).
					WhereExists(p.directMembership(d, actor))
			})
		sources = sources.UnionAll(delegated)
	}

	return db.TableSub(sources, "sources").
		Join(s.Tables.Roles+" as roles", "sources.role_key", "=", "roles.id").
		WhereGroup(func(q *db.Query) *db.Query {
			q = q.WhereGroup(func(q *db.Query) *db.Query {
				return q.WhereEq("sources.inherited", 0).WhereNull("roles.context_type").WhereNull("roles.context_id")
			})
			if contextual {
				q = q.OrWhereGroup(func(q *db.Query) *db.Query {
					return q.WhereNotNull("roles.context_type").WhereNotNull("roles.context_id").
						WhereNe("roles.context_type", "").WhereNe("roles.context_id", "")
				})
			}

			return q
		})
}

func (p *PBAC) directMembership(d db.Dialect, actor Target) *db.Query {
	s := p.config.Schema
	return whereHolder(db.Table(s.Tables.ModelHasRoles+" as memberships"), "memberships.", s.Columns.ModelMorphKey, actor).
		SelectRaw("1").
		Join(s.Tables.Roles+" as membership_roles", "memberships."+s.Columns.RolePivotKey, "=", "membership_roles.id").
		WhereRaw(exactText(d, "membership_roles.context_type") + " = " + exactText(d, "delegated.model_type")).
		WhereRaw(exactText(d, "membership_roles.context_id") + " = " + keyText(d, "delegated."+s.Columns.ModelMorphKey)).
		WhereGroup(func(q *db.Query) *db.Query {
			return q.WhereNull("delegated." + assignmentLimit).OrWhereGroup(func(q *db.Query) *db.Query {
				return q.WhereColumn("delegated."+assignmentLimit, "=", "membership_roles.id")
			})
		})
}

func selectAssignments(ctx context.Context, query *db.Query) ([]roleAssignment, error) {
	return roleColumns(query, "roles.").
		Select("sources.holder_type", "sources.holder_key", "sources.inherited").
		Get[roleAssignment](db.Writer(ctx))
}

func (p *PBAC) liveAssignments(ctx context.Context, candidates []roleAssignment) ([]roleAssignment, bool, error) {
	holders := map[string][]Key{}
	seen := map[morphIdentity]bool{}
	for _, candidate := range candidates {
		holder := Target{Type: candidate.HolderType, Key: candidate.HolderKey}
		if candidate.Inherited && slices.Contains(p.config.InheritanceHolders, holder.Type) &&
			fitsMorphKey(ctx, holder.Key, p.config.Keys.ModelMorph) && !seen[holder.identity()] {
			seen[holder.identity()] = true
			holders[holder.Type] = append(holders[holder.Type], holder.Key)
		}
	}
	live := make(map[morphIdentity]bool, len(seen))
	for morph, keys := range holders {
		if err := loadLiveHolders(ctx, morph, keys, live); err != nil {
			return nil, true, err
		}
	}

	assignments := candidates[:0]
	for _, candidate := range candidates {
		if !candidate.Inherited || live[morphIdentity{candidate.HolderType, candidate.HolderKey.String()}] {
			assignments = append(assignments, candidate)
		}
	}

	return assignments, len(seen) > 0, nil
}

func loadLiveHolders(ctx context.Context, morph string, keys []Key, live map[morphIdentity]bool) error {
	ctx = db.Writer(ctx)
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
		value := reflect.New(typ)
		if morphName(value) != morph {
			continue
		}

		table := db.TableName(typ.Name())
		if named, ok := value.Interface().(interface{ TableName() string }); ok {
			table = named.TableName()
		}
		id, err := model.KeyField(typ)
		if err == nil {
			for _, field := range db.Fields(typ) {
				if slices.Equal(field.Index, id.Index) {
					return loadLiveKeys(ctx, table, field.Column, morph, keys, live)
				}
			}
		}

		return &ConfigError{Setting: "Morphs", Reason: "holder " + morph + " has no mapped ID column"}
	}

	return nil
}

func loadLiveKeys(ctx context.Context, table, column, morph string, keys []Key, live map[morphIdentity]bool) error {
	softDeletes, err := schema.HasColumn(ctx, table, "deleted_at")
	if err != nil {
		return err
	}
	query := db.Table(table).Select(column)
	if softDeletes {
		query = query.WhereNull("deleted_at")
	}
	// Bound the parameter count independently of the size of the holder set.
	for chunk := range slices.Chunk(keys, 500) {
		bindings := make([]any, len(chunk))
		for i, key := range chunk {
			bindings[i] = key.bind()
		}
		rows, err := query.WhereIn(column, bindings).Get[Key](ctx)
		if err != nil {
			return err
		}
		for _, key := range rows {
			live[morphIdentity{morph, key.String()}] = true
		}
	}

	return nil
}
