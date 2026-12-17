package pbac_test

import (
	"context"
	"errors"
	"path/filepath"
	"slices"
	"strings"
	"sync/atomic"
	"testing"

	laravel "go.laravel.com"
	"go.laravel.com/auth"
	"go.laravel.com/config"
	"go.laravel.com/db"
	"go.laravel.com/db/sqlite"
	"go.laravel.com/laraveltest"

	"github.com/kirchDev/laravel-go-pbac"
	"github.com/kirchDev/laravel-go-pbac/migrations"
)

type loginActor struct {
	ID      int64
	resolve func() (*pbac.Target, error)
}

func (l *loginActor) PBACActor(context.Context) (*pbac.Target, error) { return l.resolve() }

func TestLoginMappingOnAbilitiesAndDiscovery(t *testing.T) {
	t.Parallel()
	person := &User{ID: 1}
	ctx := newApp(t, withConfig(func(cfg *pbac.Config) {
		cfg.Policies = map[string]pbac.AccessPolicy{
			"actor": func(_ context.Context, actor any, _ string, _ []pbac.Target, _ any) (pbac.PolicyResult, error) {
				if actor != person {
					return pbac.PolicyDeny, nil
				}
				return pbac.PolicyAbstain, nil
			},
		}
		cfg.Conditions = map[string]pbac.Condition{
			"person": func(_ context.Context, actor any, _ pbac.Permission, _ []pbac.Target, record any) (bool, error) {
				return actor == person && record.(*Post).ID == 1, nil
			},
		}
	})).Context()
	team := &Team{ID: 7}
	active := within(t, ctx, team)
	editor := teamRole(t, ctx, team.ID, "editor")
	check(t, editor.GivePermissionToWhen(ctx, "edit", "person"))
	hold(t, ctx, person, editor)
	must(pbac.CreatePolicyEntry(ctx, pbac.PolicySettings{Name: "actor", Audience: pbac.PolicyUsers, Permissions: []string{"edit"}}))
	login := &loginActor{ID: 1}
	calls := 0
	login.resolve = func() (*pbac.Target, error) {
		calls++
		identity := pbac.TargetOf(person)
		return &identity, nil
	}
	post := pbac.TargetOf(&Post{ID: 1})
	check(t, auth.AuthorizeFor(active, login, pbac.Ability[loginActor]("edit", post)))
	if must(pbac.Inspect(active, login, "edit", post)).Allowed() || must(pbac.HasRole(active, login, editor)) {
		t.Fatal("direct inspection and role reads must use the login's own identity")
	}
	calls = 0
	results := must(pbac.InspectMany(active, login, "edit", []pbac.Target{post, pbac.TargetOf(&Post{ID: 2}), post}))
	if calls != 1 || !results[0].Allowed() || results[1].Allowed() || !results[2].Allowed() {
		t.Fatalf("mapping called %d times, batch returned %v", calls, results)
	}
	candidates := must(pbac.PermissionCandidates(ctx, login, "edit", "team"))
	contexts := must(pbac.RoleContexts(ctx, login, "team"))
	if !candidates.Managed || !candidates.RequiresInspection || !candidates.Global ||
		len(candidates.Contexts) != 1 || len(contexts) != 1 || contexts[0].Key.String() != "7" {
		t.Fatalf("unexpected discovery %v and role contexts %v", candidates, contexts)
	}

	unavailable := errors.New("profile unavailable")
	login.resolve = func() (*pbac.Target, error) { return nil, unavailable }
	_, err := pbac.PermissionCandidates(ctx, login, "edit", "team")
	if !errors.Is(err, unavailable) {
		t.Errorf("candidate discovery error = %v", err)
	}
	_, err = pbac.RoleContexts(ctx, login, "team")
	if !errors.Is(err, unavailable) {
		t.Errorf("role context discovery error = %v", err)
	}
	if err := auth.AuthorizeFor(active, login, pbac.Ability[loginActor]("edit", post)); denialMessage(err) != pbac.ReasonActorResolutionFailed {
		t.Fatalf("managed mapping failure = %v", err)
	}
	fallback := pbac.AbilityOr("unmanaged", func(_ context.Context, user *loginActor) error {
		return auth.Allow(user == login)
	}, post)
	check(t, auth.AuthorizeFor(active, login, fallback))

	check(t, pbac.AssignRoleIn(ctx, pbac.Global(), login, role(t, ctx, "login", "self")))
	login.resolve = func() (*pbac.Target, error) {
		identity := pbac.TargetOf(login)
		return &identity, nil
	}
	check(t, auth.AuthorizeFor(ctx, login, pbac.Ability[loginActor]("self")))
}

type contextualPost struct {
	ID      int64
	parents []any
	broken  bool
}

func (r *contextualPost) PBACContexts() []any {
	if r.broken {
		panic("context unavailable")
	}
	return r.parents
}

func TestBatchHandlesMappingAndContextFailuresPerRecord(t *testing.T) {
	t.Parallel()
	ctx := newApp(t, withConfig(func(cfg *pbac.Config) {
		cfg.Policies = map[string]pbac.AccessPolicy{
			"guard": func(_ context.Context, _ any, _ string, _ []pbac.Target, record any) (pbac.PolicyResult, error) {
				if record.(*contextualPost).ID == 2 {
					return pbac.PolicyDeny, nil
				}
				return pbac.PolicyAbstain, nil
			},
		}
	})).Context()
	team := &Team{ID: 7}
	user := &User{ID: 1}
	hold(t, ctx, user, teamRole(t, ctx, team.ID, "editor", "edit"))
	owned := &contextualPost{ID: 2, parents: []any{nil, (*Team)(nil), team}}
	outside := &contextualPost{ID: 3}
	broken := &contextualPost{ID: 4, broken: true}
	unavailable := &loginActor{ID: 1, resolve: func() (*pbac.Target, error) { return nil, nil }}
	targets := []pbac.Target{pbac.TargetOf(owned), pbac.TargetOf(outside), pbac.TargetOf(broken)}
	in := within(t, ctx, team)
	if !allows(t, in, user, "edit", targets[0]) {
		t.Fatal("a declared context survives nil relationships")
	}
	owned.broken = true
	if got := must(pbac.Inspect(in, user, "edit", targets[0])); got.Reason() != pbac.ReasonContextResolutionFailed {
		t.Fatalf("a cached allowance masked a context error: %v", got)
	}
	owned.broken = false
	batch := must(pbac.InspectMany(in, user, "edit", targets))
	if !batch[0].Allowed() || batch[1].Allowed() || batch[2].Reason() != pbac.ReasonContextResolutionFailed {
		t.Fatalf("unexpected context batch %+v", batch)
	}
	if must(pbac.InspectMany(ctx, user, "native", targets))[2] != nil {
		t.Fatal("an unmanaged ability can defer after a context failure")
	}
	nonModel := 1
	if decision := must(pbac.InspectMany(ctx, &nonModel, "native", targets))[2]; decision.Reason() != pbac.ReasonActorNotModel {
		t.Fatalf("batch decision with a non-model and failed context = %v", decision)
	}

	must(pbac.CreatePolicyEntry(ctx, pbac.PolicySettings{Name: "guard", Audience: pbac.PolicyUsers, AllPermissions: true, Context: team}))
	batch = must(pbac.InspectMany(ctx, user, "native", targets))
	if batch[0].Reason() != pbac.ReasonPolicyDenied || batch[1] != nil || batch[2].Reason() != pbac.ReasonContextResolutionFailed {
		t.Fatalf("unexpected policy batch %+v", batch)
	}
	batch = must(pbac.InspectMany(ctx, unavailable, "native", targets))
	if batch[0].Reason() != pbac.ReasonActorResolutionFailed || batch[1] != nil || batch[2].Reason() != pbac.ReasonActorResolutionFailed {
		t.Fatalf("unexpected mapping failure batch %+v", batch)
	}
}

func TestRecordIdentityAndExactMorphKeys(t *testing.T) {
	t.Parallel()
	ctx := newApp(t).Context()
	user := &User{ID: 7}
	role := role(t, ctx, "reader", "broad")
	hold(t, ctx, user, role)
	stored := pbac.TargetOf(&Post{ID: 7})
	check(t, role.GivePermissionTo(ctx, "specific", stored))
	invalid := pbac.Target{Type: stored.Type, Key: pbac.TextKey("07")}
	canonical := pbac.Target{Type: stored.Type, Key: pbac.TextKey("7")}
	draft := stored.Draft()
	var absent *Post
	for _, target := range []pbac.Target{invalid, draft, pbac.TargetOf(absent), pbac.TargetOf(&Post{})} {
		if !allows(t, ctx, user, "broad", target) || allows(t, ctx, user, "specific", target) {
			t.Errorf("target %v should only match a broad grant", target)
		}
	}
	decisions := must(pbac.InspectMany(ctx, user, "specific", []pbac.Target{stored, draft, invalid, canonical}))
	if !decisions[0].Allowed() || decisions[1].Allowed() || decisions[2].Allowed() || !decisions[3].Allowed() {
		t.Fatal("batch should match exact persisted target identities")
	}
	for _, text := range []string{"07", "7.0", "7e0", "-7", " 7", "9223372036854775808"} {
		holder := &pbac.Target{Type: "user", Key: pbac.TextKey(text)}
		if must(pbac.Allows(ctx, holder, "specific", stored)) || len(must(pbac.Roles(ctx, holder))) != 0 {
			t.Errorf("invalid holder %q acquired roles", text)
		}
	}
	canonicalHolder := &pbac.Target{Type: "user", Key: pbac.TextKey("7")}
	if !must(pbac.Allows(ctx, canonicalHolder, "specific", stored)) {
		t.Fatal("canonical text and integer bindings name the same stored holder")
	}

	team := &Team{ID: 7}
	hold(t, ctx, user, teamRole(t, ctx, team.ID, "editor", "team.edit"))
	active := within(t, ctx, team)
	if !allows(t, active, user, "team.edit", pbac.TargetOf(team)) ||
		allows(t, active, user, "team.edit", pbac.TargetOf(&Team{ID: 8})) ||
		!allows(t, active, user, "team.edit", stored) {
		t.Fatal("same-type context roles apply to their own record, and broad grants still apply to other types")
	}
}

func TestBatchReadsAreBoundedForLargeRecordAndContextSets(t *testing.T) {
	t.Parallel()
	var queryCount atomic.Int64
	var count atomic.Bool
	ctx := newApp(t, withConfig(func(cfg *pbac.Config) {
		cfg.InheritanceHolders = []string{"team"}
		cfg.Conditions = map[string]pbac.Condition{
			"owned": func(_ context.Context, _ any, _ pbac.Permission, _ []pbac.Target, record any) (bool, error) {
				return record.(*Post).ID%2 == 0, nil
			},
		}
	}), laraveltest.OptionFunc(func(_ testing.TB, options *laravel.Options) {
		options.Morphs = []any{Team{}}
		options.QueryListener = func(_ context.Context, q db.ExecutedQuery) {
			if count.Load() && strings.HasPrefix(strings.ToLower(q.SQL), "select") {
				queryCount.Add(1)
			}
		}
	})).Context()
	const size = 1500
	user, holder := &User{ID: 1}, &Team{ID: size + 1}
	must(db.Exec(ctx, "create table teams (id integer primary key)"))
	check(t, db.Table("teams").Insert(ctx, db.Values{"id": holder.ID}))
	editor := teamRole(t, ctx, size, "editor", "list")
	check(t, editor.GivePermissionToWhen(ctx, "edit", "owned"))
	hold(t, ctx, user, teamRole(t, ctx, holder.ID, "member"))
	check(t, pbac.AssignRoleIn(ctx, editor.Place(), holder, editor))
	scopes := make([]any, size)
	records := make([]pbac.Target, size)
	for i := range size {
		scopes[i] = &Team{ID: int64(i + 1)}
		records[i] = pbac.TargetOf(&Post{ID: int64(i + 1)})
	}
	active := within(t, ctx, scopes...)
	if !allows(t, active, user, "edit", records[1]) || !slices.Equal(must(pbac.PermissionNames(active, user)), []string{"list"}) {
		t.Fatal("single checks and name lists must support very large active sets")
	}
	check(t, db.Transaction(active, func(tx context.Context) error {
		count.Store(true)
		decisions, err := pbac.InspectMany(tx, user, "edit", records)
		count.Store(false)
		check(t, err)
		for i, decision := range decisions {
			if decision.Allowed() != (i%2 == 1) {
				t.Fatalf("record %d decision = %v", i, decision)
			}
		}
		if n := queryCount.Load(); n < 4 || n > 5 {
			t.Fatalf("batch issued %d selects, want policies, permission, grants and a live-holder lookup", n)
		}
		return nil
	}))
}

func TestDiscoveryUsesOptedInLiveMembershipAndKeepsTargetScopes(t *testing.T) {
	t.Parallel()
	for _, inherit := range []bool{false, true} {
		name := "direct only"
		if inherit {
			name = "with inheritance"
		}
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			ctx := newApp(t, withConfig(func(cfg *pbac.Config) {
				if inherit {
					cfg.InheritanceHolders = []string{"team"}
				}
			}), laraveltest.OptionFunc(func(_ testing.TB, options *laravel.Options) {
				options.Morphs = []any{Team{}}
			})).Context()
			must(db.Exec(ctx, "create table teams (id integer primary key, deleted_at text)"))
			must(db.Exec(ctx, "insert into teams (id) values (7)"))
			user, team := &User{ID: 1}, &Team{ID: 7}
			member := teamRole(t, ctx, team.ID, "member")
			lead := teamRole(t, ctx, team.ID, "lead")
			direct := teamRole(t, ctx, 8, "reader", "read")
			inherited := teamRole(t, ctx, 9, "reader")
			restricted := teamRole(t, ctx, 10, "lead")
			global := role(t, ctx, "global")
			target := pbac.TargetOf(&Post{ID: 2})
			check(t, inherited.GivePermissionTo(ctx, "read", target))
			check(t, global.GivePermissionTo(ctx, "read", target))
			hold(t, ctx, user, member, direct, global)
			check(t, pbac.AssignRoleIn(ctx, inherited.Place(), team, pbac.OnlyForRole(inherited, member)))
			check(t, pbac.AssignRoleIn(ctx, restricted.Place(), team, pbac.OnlyForRole(restricted, lead)))

			active := within(t, ctx, &Team{ID: 9})
			ids := func(targets []pbac.Target) []string {
				keys := make([]string, len(targets))
				for i, scope := range targets {
					keys[i] = scope.Key.String()
				}
				return keys
			}
			want := []string{"7", "8"}
			if inherit {
				want = append(want, "9")
			}
			if got := ids(must(pbac.RoleContexts(active, user, "team"))); !slices.Equal(got, want) {
				t.Fatalf("context IDs = %v, want %v", got, want)
			}
			candidates := must(pbac.PermissionCandidates(active, user, "read", "team"))
			if !candidates.Managed || candidates.Global || candidates.RequiresInspection ||
				!slices.Equal(ids(candidates.Contexts), []string{"8"}) || candidates.Targets[0].Context != nil {
				t.Fatalf("unexpected coverage %+v", candidates)
			}
			wantTargets := 1
			if inherit {
				wantTargets = 2
			}
			if len(candidates.Targets) != wantTargets ||
				inherit && candidates.Targets[1].Context.Key.String() != "9" ||
				!slices.Equal(ids(pbac.Contexts(active)), []string{"9"}) {
				t.Fatalf("target scopes or active contexts changed: %+v", candidates)
			}
			if got := must(pbac.HasRole(active, user, inherited)); got != inherit {
				t.Fatalf("inherited role = %v, want %v", got, inherit)
			}
			must(db.Exec(ctx, "delete from teams where id = 7"))
			if got := ids(must(pbac.RoleContexts(active, user, "team"))); !slices.Equal(got, []string{"7", "8"}) {
				t.Fatalf("missing holder still contributes a role: %v", got)
			}
		})
	}
}

func TestMalformedEmptyRoleScopeNeverBecomesGlobal(t *testing.T) {
	t.Parallel()
	ctx := newApp(t).Context()
	user := &User{ID: 1}
	editor := role(t, ctx, "reader", "read")
	hold(t, ctx, user, editor)
	must(db.Table("roles").WhereEq("id", editor.ID).Update(ctx, db.Values{"context_type": "", "context_id": ""}))
	if allows(t, ctx, user, "read") ||
		must(pbac.InspectMany(ctx, user, "read", []pbac.Target{pbac.TargetOf(&Post{ID: 1})}))[0].Allowed() ||
		len(must(pbac.PermissionNames(ctx, user))) != 0 ||
		must(pbac.PermissionCandidates(ctx, user, "read", "team")).Global {
		t.Fatal("an empty stored scope must never grant global access")
	}
}

func TestExactPermissionNameCollisionPreservesExistingPolicy(t *testing.T) {
	t.Parallel()
	ctx := newApp(t, withConfig(func(cfg *pbac.Config) {
		cfg.Policies = map[string]pbac.AccessPolicy{
			"guard": func(context.Context, any, string, []pbac.Target, any) (pbac.PolicyResult, error) {
				return pbac.PolicyDeny, nil
			},
		}
	})).Context()
	must(db.Exec(ctx, "create unique index folded_permissions_name on permissions(name collate nocase)"))
	must(pbac.FindOrCreatePermission(ctx, "Read"))
	if _, err := pbac.FindOrCreatePermission(ctx, "READ"); !db.IsUniqueViolation(err) {
		t.Fatalf("conflicting spelling returned %v", err)
	}
	policy := pbac.PolicySettings{Name: "guard", Audience: pbac.PolicyUsers, Permissions: []string{"Read"}}
	key := must(pbac.CreatePolicyEntry(ctx, policy))
	policy.Permissions = []string{"READ"}
	if _, err := pbac.CreatePolicyEntry(ctx, policy); err == nil {
		t.Fatal("policy creation accepted a different spelling")
	}
	if err := pbac.ReplacePolicyEntry(ctx, key, policy); err == nil {
		t.Fatal("policy replacement accepted a different spelling")
	}
	user := &User{ID: 1}
	if got := must(pbac.Inspect(ctx, user, "Read")); got.Reason() != pbac.ReasonPolicyDenied {
		t.Fatalf("failed replacement lost its policy link: %v", got)
	}
	if must(pbac.FindPermission(ctx, "READ")) != nil || must(pbac.Inspect(ctx, user, "READ")) != nil {
		t.Fatal("a different spelling must defer to the application")
	}
	found := must(pbac.FindPermission(ctx, "Read"))
	found.Name = "changed"
	if got := must(pbac.FindPermission(ctx, "Read")); got.Name != "Read" {
		t.Fatal("changing the returned permission must not affect cached lookups")
	}
}

func TestNamedStorageKeepsTransactionsAndHolderOriginsDistinct(t *testing.T) {
	t.Parallel()
	client := laraveltest.New(t, laravel.Options{
		Drivers: []db.Driver{sqlite.Driver}, Packages: []laravel.Package{pbac.New(func(cfg *pbac.Config) {
			cfg.Connection = "authorization"
			cfg.Policies = map[string]pbac.AccessPolicy{
				"guard": func(context.Context, any, string, []pbac.Target, any) (pbac.PolicyResult, error) {
					return pbac.PolicyAbstain, nil
				},
			}
		})},
		Configure: func(cfg *config.Config, _ *config.Env) {
			cfg.Database.Connections = map[string]config.Connection{"authorization": {URL: "sqlite::memory:"}}
		},
	}, laraveltest.Env(map[string]string{"DATABASE_URL": "sqlite::memory:"}))
	client.Command("migrate --force --database=authorization").AssertSuccessful()
	ctx := client.Context()
	storage := db.Connection(ctx, "authorization")
	holder := pbac.TargetOf(&User{ID: 1}).OnConnection(storage)
	foreign := pbac.TargetOf(&User{ID: 1}).OnConnection(ctx)
	team := pbac.TargetOf(&Team{ID: 6}).OnConnection(ctx)
	record := pbac.TargetOf(&Post{ID: 1}).OnConnection(ctx).Within(&team)
	editor := must(pbac.FindOrCreateRoleIn(ctx, pbac.In(&team), "reader"))
	check(t, editor.GivePermissionTo(ctx, "read", record))
	check(t, pbac.AssignRoleIn(ctx, editor.Place(), &holder, editor))
	must(pbac.CreatePolicyEntry(ctx, pbac.PolicySettings{Name: "guard", Audience: pbac.PolicyUsers, Permissions: []string{"read"}, Context: &team}))
	in := within(t, ctx, &team)
	if !must(pbac.Inspect(in, &holder, "read", record)).Allowed() ||
		must(pbac.Inspect(in, &foreign, "read", record)).Reason() != pbac.ReasonConnectionMismatch ||
		must(pbac.Inspect(in, &foreign, "native", record)) != nil {
		t.Fatal("caller-side targets and contexts are allowed, while a foreign holder cannot acquire access")
	}
	if !must(pbac.InspectMany(in, &holder, "read", []pbac.Target{record}))[0].Allowed() ||
		must(pbac.InspectMany(in, &foreign, "read", []pbac.Target{record}))[0].Reason() != pbac.ReasonConnectionMismatch ||
		len(must(pbac.RoleContexts(in, &foreign, "team"))) != 0 {
		t.Fatal("batch and discovery must respect holder provenance")
	}

	rollback := errors.New("rollback")
	err := db.Transaction(within(t, storage, &team), func(tx context.Context) error {
		check(t, pbac.RemoveRoleIn(tx, editor.Place(), &holder, editor))
		if must(pbac.Inspect(tx, &holder, "read", record)).Allowed() {
			t.Fatal("PBAC must read its named connection's active transaction")
		}
		return rollback
	})
	if !errors.Is(err, rollback) || !must(pbac.Inspect(in, &holder, "read", record)).Allowed() {
		t.Fatal("a rolled-back transaction must not publish a denial to the request cache")
	}
}

func TestTargetSnapshotsKeepTheOriginalHeldAndTargetedKeys(t *testing.T) {
	t.Parallel()
	user := &User{ID: 1}
	post := &Post{ID: 9}
	ctx := newApp(t, withConfig(func(cfg *pbac.Config) {
		cfg.Conditions = map[string]pbac.Condition{
			"original models": func(_ context.Context, actor any, _ pbac.Permission, _ []pbac.Target, record any) (bool, error) {
				return actor == user && record == post, nil
			},
		}
	})).Context()
	holder := pbac.TargetOf(user)
	target := pbac.TargetOf(post)
	editor := role(t, ctx, "editor")
	check(t, editor.GivePermissionToWhen(ctx, "edit", "original models", target))
	check(t, pbac.AssignRoleIn(ctx, pbac.Global(), &holder, editor))

	user.ID, post.ID = 2, 10
	if !must(pbac.Allows(ctx, &holder, "edit", target)) ||
		must(pbac.Allows(ctx, user, "edit", target)) ||
		must(pbac.Allows(ctx, &holder, "edit", pbac.TargetOf(post))) {
		t.Fatal("snapshot keys remain stable while callbacks receive the original models")
	}
	candidates := must(pbac.PermissionCandidates(ctx, &holder, "edit", "team"))
	if len(candidates.Targets) != 1 || candidates.Targets[0].Target.Key.String() != "9" {
		t.Fatalf("discovery used the mutated target key: %+v", candidates)
	}
}

func TestUUIDMorphKeysUseTheStoredSpelling(t *testing.T) {
	t.Parallel()
	ctx := newApp(t, withConfig(func(cfg *pbac.Config) {
		cfg.Keys.ModelMorph, cfg.Keys.TargetMorph = pbac.KeyUUID, pbac.KeyUUID
	})).Context()
	const key = "0190C3E2-7B3A-7CC0-8F00-000000000001"
	actor := &Member{ID: key}
	record := pbac.Target{Type: "post", Key: pbac.TextKey(key)}
	r := role(t, ctx, "reader")
	check(t, r.GivePermissionTo(ctx, "read", record))
	check(t, pbac.AssignRoleIn(ctx, pbac.Global(), actor, r))
	if !must(pbac.Allows(ctx, actor, "read", record)) ||
		must(pbac.Allows(ctx, &Member{ID: strings.ToLower(key)}, "read", record)) ||
		must(pbac.Allows(ctx, actor, "read", pbac.Target{Type: record.Type, Key: pbac.TextKey(strings.ToLower(key))})) {
		t.Fatal("text UUID keys must compare byte for byte")
	}
}

func TestAuthorizationReadsTheWriterAndCachesByResolvedConnection(t *testing.T) {
	t.Parallel()
	ctx := newApp(t).Context()
	dir := t.TempDir()
	writerURL := "sqlite://" + filepath.Join(dir, "writer.sqlite")
	readerURL := "sqlite://" + filepath.Join(dir, "reader.sqlite")
	open := func(settings db.Config) *db.DB {
		conn := must(db.Open(settings, sqlite.Driver))
		t.Cleanup(func() { check(t, conn.Close()) })

		return conn
	}
	writer, replica := open(db.Config{URL: writerURL}), open(db.Config{URL: readerURL})
	for _, conn := range []*db.DB{writer, replica} {
		must((db.Migrator{DB: conn, Migrations: migrations.All}).Migrate(ctx))
	}
	must(pbac.FindOrCreatePermission(replica.Context(ctx), "read"))
	primary := open(db.Config{URL: writerURL, ReadHosts: []string{readerURL}}).Context(ctx)
	separate := replica.Context(ctx)
	user := &User{ID: 1}
	must(pbac.FindOrCreatePermission(primary, "other"))
	hold(t, primary, user, role(t, primary, "reader", "read"))

	record := pbac.TargetOf(&Post{ID: 1})
	first := must(pbac.Inspect(primary, user, "read", record))
	second := must(pbac.Inspect(separate, user, "read", record))
	if !first.Allowed() || second.Allowed() ||
		must(pbac.Inspect(primary, user, "read", record)) != first ||
		must(pbac.Inspect(separate, user, "read", record)) != second {
		t.Fatal("permission IDs, grants and decisions must come from the writer and stay with that connection")
	}
	if !must(pbac.InspectMany(primary, user, "read", []pbac.Target{record}))[0].Allowed() ||
		!must(pbac.PermissionCandidates(primary, user, "read", "team")).Global ||
		!slices.Equal(must(pbac.PermissionNames(primary, user)), []string{"read"}) {
		t.Fatal("batch and discovery must read permission IDs and grants from the writer")
	}
}
