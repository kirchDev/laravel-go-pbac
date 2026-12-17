package pbac_test

import (
	"context"
	"errors"
	"net/http"
	"slices"
	"testing"

	"go.laravel.com/db"

	"github.com/kirchDev/laravel-go-pbac"
)

func TestARoleOfAnActiveContextGrantsItsPermissions(t *testing.T) {
	t.Parallel()
	ctx := newApp(t).Context()
	user := &User{ID: 1}
	hold(t, ctx, user, teamRole(t, ctx, 7, "editor", "posts.update"))

	if allows(t, ctx, user, "posts.update") {
		t.Fatal("without an active context, a team's role doesn't count")
	}
	if allows(t, within(t, ctx, &Team{ID: 8}), user, "posts.update") {
		t.Fatal("the role of team 7 doesn't count in team 8")
	}
	if !allows(t, within(t, ctx, &Team{ID: 7}), user, "posts.update") {
		t.Fatal("the role of team 7 counts while team 7 is active")
	}
}

func TestOneMatchingRoleAmongSeveralActiveContextsIsEnough(t *testing.T) {
	t.Parallel()
	ctx := newApp(t).Context()
	user := &User{ID: 1}
	hold(t, ctx, user, teamRole(t, ctx, 7, "editor", "posts.update"))

	both := within(t, ctx, &Team{ID: 8}, &pbac.Target{Type: "project", Key: pbac.TextKey("p-1")}, &Team{ID: 7})
	if !allows(t, both, user, "posts.update") {
		t.Fatal("team 7 is one of the active contexts")
	}
	got := pbac.Contexts(both)
	if len(got) != 3 || got[0].String() != "project:p-1" || got[1].String() != "team:7" || got[2].String() != "team:8" {
		t.Fatalf("got %v, want the three contexts ordered by type and key", got)
	}
}

func TestAGlobalRoleCountsInEveryContext(t *testing.T) {
	t.Parallel()
	ctx := newApp(t).Context()
	user := &User{ID: 1}
	hold(t, ctx, user, role(t, ctx, "support", "tickets.view"))

	for name, in := range map[string][]any{"none": nil, "one": {&Team{ID: 7}}, "two": {&Team{ID: 7}, &Team{ID: 8}}} {
		if !allows(t, within(t, ctx, in...), user, "tickets.view") {
			t.Errorf("%s active: the global role counts", name)
		}
	}
}

func TestNoActiveContextMeansOnlyGlobalRoles(t *testing.T) {
	t.Parallel()
	ctx := newApp(t).Context()
	user := &User{ID: 1}
	hold(t, ctx, user, teamRole(t, ctx, 7, "editor", "posts.update"))

	in := within(t, ctx, &Team{ID: 7})
	if allows(t, within(t, in), user, "posts.update") {
		t.Fatal("an empty set replaces the active contexts")
	}
	if len(pbac.Contexts(ctx)) != 0 || len(pbac.Contexts(within(t, in))) != 0 {
		t.Fatal("no contexts are active by default, or after setting none")
	}
}

func TestTheOrderAndDuplicatesOfContextsDoNotMatter(t *testing.T) {
	t.Parallel()
	ctx := newApp(t).Context()
	a, b := &Team{ID: 7, Name: "a"}, &Team{ID: 8, Name: "b"}

	one := pbac.Contexts(within(t, ctx, a, b, a, &Team{ID: 7, Name: "a"}))
	other := pbac.Contexts(within(t, ctx, b, a))
	if !slices.Equal(one, other) || len(one) != 2 {
		t.Fatalf("got %v and %v, want the same two contexts", one, other)
	}
}

// Workspace is a context with a field the database never sees.
type Workspace struct {
	ID      int64
	Name    string
	Visited bool `db:"-"`
}

func TestCopiesOfOneContextCountOnceWhenTheyStoreTheSame(t *testing.T) {
	t.Parallel()
	ctx := newApp(t).Context()

	active := pbac.Contexts(within(t, ctx, &Workspace{ID: 7, Name: "a"}, &Workspace{ID: 7, Name: "a", Visited: true}))
	if len(active) != 1 || active[0].String() != "workspace:7" {
		t.Fatalf("got %v, want the one workspace: a field that isn't stored says nothing about the row", active)
	}

	_, err := pbac.WithContexts(ctx, &Workspace{ID: 7, Name: "a"}, &Workspace{ID: 7, Name: "b", Visited: true})
	var invalid *pbac.InvalidContextError
	if !errors.As(err, &invalid) {
		t.Fatalf("got %v, want an invalid-context error for another stored value", err)
	}
}

type DirectoryTeam struct {
	Label string `db:"name"`
	ID    int64
}

func (DirectoryTeam) MorphName() string { return "team" }

func TestCopiesOfOneContextWithTheSameColumnsCountOnceAcrossModelTypes(t *testing.T) {
	t.Parallel()
	ctx := newApp(t).Context()

	activeCtx, err := pbac.WithContexts(ctx, &Team{ID: 7, Name: "Support"}, &DirectoryTeam{ID: 7, Label: "Support"})
	if err != nil {
		t.Fatal(err)
	}
	active := pbac.Contexts(activeCtx)
	if len(active) != 1 || active[0].String() != "team:7" {
		t.Fatalf("got %v, want the one team", active)
	}
}

func TestCopiesOfOneContextThatDifferAreAnError(t *testing.T) {
	t.Parallel()
	ctx := newApp(t).Context()
	before := within(t, ctx, &Team{ID: 3})

	for name, contexts := range map[string][]any{
		"another attribute value":  {&Team{ID: 7, Name: "a"}, &Team{ID: 7, Name: "b"}},
		"a missing attribute":      {&Team{ID: 7, Name: "a"}, &Team{ID: 7}},
		"a target beside a model":  {&Team{ID: 7}, &pbac.Target{Type: "team", Key: pbac.IntKey(7)}},
		"another key type":         {&pbac.Target{Type: "team", Key: pbac.IntKey(7)}, &pbac.Target{Type: "team", Key: pbac.TextKey("7")}},
		"a missing column":         {&Team{ID: 7}, &Squad{ID: 7}},
		"nil":                      {nil},
		"a value that is no model": {"team:7"},
		"a model without a key":    {&Team{}},
		"a target without a type":  {&pbac.Target{Key: pbac.IntKey(1)}},
	} {
		got, err := pbac.WithContexts(before, contexts...)
		var invalid *pbac.InvalidContextError
		if !errors.As(err, &invalid) || invalid.StatusCode() != http.StatusInternalServerError {
			t.Errorf("%s: got %v, want an invalid-context error", name, err)
		}
		if active := pbac.Contexts(got); len(active) != 1 || active[0].String() != "team:3" {
			t.Errorf("%s: got %v, want the previous contexts to stay active", name, active)
		}
	}
}

// Squad shares the morph type of Team.
type Squad struct {
	ID int64
}

func (Squad) MorphName() string { return "team" }

// Record holds the key of the models that embed it.
type Record struct {
	ID int64
}

// Tenant takes its key from an embedded pointer, which is nil until set.
type Tenant struct {
	*Record
	Name string
}

func TestAContextWhoseKeyIsNotThereIsAnError(t *testing.T) {
	t.Parallel()
	ctx := newApp(t).Context()
	before := within(t, ctx, &Tenant{Record: &Record{ID: 3}})

	got, err := pbac.WithContexts(before, &Tenant{Name: "a"})
	var invalid *pbac.InvalidContextError
	if !errors.As(err, &invalid) {
		t.Fatalf("got %v, want an invalid-context error", err)
	}
	if active := pbac.Contexts(got); len(active) != 1 || active[0].String() != "tenant:3" {
		t.Fatalf("got %v, want the previous contexts to stay active", active)
	}
}

func TestARecordsContextsLimitWhichContextRolesCount(t *testing.T) {
	t.Parallel()
	ctx := newApp(t).Context()
	user := &User{ID: 1}
	hold(t, ctx, user, teamRole(t, ctx, 7, "editor", "projects.update"), teamRole(t, ctx, 8, "viewer", "projects.view"))
	in := within(t, ctx, &Team{ID: 7}, &Team{ID: 8})

	ofSeven := pbac.TargetOf(&Project{ID: 1, Teams: []int64{7}})
	if !allows(t, in, user, "projects.update", ofSeven) {
		t.Fatal("team 7 is active and named by the record")
	}
	if allows(t, in, user, "projects.view", ofSeven) {
		t.Fatal("team 8 is active, but the record doesn't name it")
	}
	if allows(t, within(t, ctx, &Team{ID: 8}), user, "projects.update", ofSeven) {
		t.Fatal("the record names team 7, but it isn't active")
	}
	if !allows(t, in, user, "projects.view", pbac.TargetOf(&Project{ID: 2, Teams: []int64{8, 7, 8}})) {
		t.Fatal("a record names several contexts in any order, duplicates included")
	}
}

func TestARecordWithoutContextsLeavesOnlyGlobalRoles(t *testing.T) {
	t.Parallel()
	ctx := newApp(t).Context()
	user := &User{ID: 1}
	hold(t, ctx, user, teamRole(t, ctx, 7, "editor", "projects.update"), role(t, ctx, "support", "projects.view"))
	in := within(t, ctx, &Team{ID: 7})

	orphan := pbac.TargetOf(&Project{ID: 1})
	if allows(t, in, user, "projects.update", orphan) {
		t.Fatal("a record that names no contexts lets no context role count")
	}
	if !allows(t, in, user, "projects.view", orphan) {
		t.Fatal("a global role always counts")
	}
	if !allows(t, in, user, "projects.update", pbac.TargetOf(&Post{ID: 1})) {
		t.Fatal("a record that says nothing about contexts is not limited")
	}
}

func TestAHandBuiltTargetExpressesEachState(t *testing.T) {
	t.Parallel()
	ctx := newApp(t).Context()
	user := &User{ID: 1}
	hold(t, ctx, user, teamRole(t, ctx, 7, "editor", "projects.update"))
	in := within(t, ctx, &Team{ID: 7})
	target := pbac.Target{Type: "project", Key: pbac.IntKey(1)}

	if !allows(t, in, user, "projects.update", target) {
		t.Fatal("a target that declares nothing is not limited")
	}
	if allows(t, in, user, "projects.update", target.Within()) {
		t.Fatal("a target that declares no contexts lets no context role count")
	}
	if !allows(t, in, user, "projects.update", target.Within(&pbac.Target{Type: "team", Key: pbac.TextKey("7")})) {
		t.Fatal("a context is the same one whatever type its key has")
	}
	if allows(t, in, user, "projects.update", target.Within(&Team{ID: 8})) {
		t.Fatal("team 8 is named, team 7 is active")
	}
}

func TestAnInvalidDeclaredContextFailsTheCheck(t *testing.T) {
	t.Parallel()
	ctx := newApp(t).Context()
	user := &User{ID: 1}
	hold(t, ctx, user, role(t, ctx, "support", "projects.view"))

	for name, target := range map[string]pbac.Target{
		"a model without a key":  pbac.TargetOf(&Project{ID: 1, Teams: []int64{0}}),
		"differing copies":       pbac.Target{Type: "project", Key: pbac.IntKey(1)}.Within(&Team{ID: 7, Name: "a"}, &Team{ID: 7}),
		"a key that isn't there": pbac.Target{Type: "project", Key: pbac.IntKey(1)}.Within(&Tenant{Name: "a"}),
	} {
		decision, err := pbac.Inspect(ctx, user, "projects.view", target)
		if err != nil || decision == nil || decision.Reason() != pbac.ReasonContextResolutionFailed {
			t.Errorf("%s: got %v and %v, want a context resolution denial", name, decision, err)
			continue
		}
		if trace := decision.Trace().All(); len(trace) != 1 || trace[0].Step != "context_resolution_failed" {
			t.Errorf("%s: got trace %v, want the record's context load failure", name, trace)
		}
	}
}

func TestTheTraceNamesTheContextThatGrantedAccess(t *testing.T) {
	t.Parallel()
	ctx := pbac.WithUnredactedTrace(newApp(t).Context())
	user := &User{ID: 1}
	support := role(t, ctx, "support", "tickets.view")
	editor := teamRole(t, ctx, 7, "editor", "posts.update")
	teamRole(t, ctx, 8, "editor", "posts.update")
	owner := teamRole(t, ctx, 8, "owner", "posts.update", "tickets.view")
	hold(t, ctx, user, support, editor, owner)
	in := within(t, ctx, &Team{ID: 7}, &Team{ID: 8})

	grant := func(ability string, target ...pbac.Target) map[string]any {
		entries := must(pbac.Inspect(in, user, ability, target...)).Trace().Visible()
		if entries[0].Step != "role_permission_grant" || entries[1].Step != "role_permission_query" {
			t.Fatalf("got %v, want the grant before the query", entries)
		}
		fields := map[string]any{}
		for _, field := range entries[0].Context {
			fields[field.Key] = field.Value
		}

		return fields
	}

	if got := grant("posts.update"); got["role"] != "editor" || got["context_type"] != "team" || got["context_id"] != "7" ||
		got["role_id"] != editor.ID.String() {
		t.Fatalf("got %v, want the first granting role by id, team 7's editor", got)
	}
	if got := grant("posts.update", pbac.TargetOf(&Project{ID: 1, Teams: []int64{8}})); got["role"] != "owner" || got["context_id"] != "8" {
		t.Fatalf("got %v, want team 8's owner, the only role that counts for the record", got)
	}
	if got := grant("tickets.view"); got["role"] != "support" || got["context_type"] != "" || got["context_id"] != "" {
		t.Fatalf("got %v, want the global role with an empty context", got)
	}

	denied := must(pbac.Inspect(ctx, &User{ID: 2}, "posts.update")).Trace().Visible()
	if denied[0].Step != "role_permission_query" {
		t.Fatalf("got %v, want no grant step for a denial", denied)
	}

	forced := true
	production := newApp(t, withConfig(func(cfg *pbac.Config) { cfg.RedactTraces = &forced })).Context()
	hold(t, production, user, teamRole(t, production, 7, "editor", "posts.update"))
	for _, entry := range must(pbac.Inspect(within(t, production, &Team{ID: 7}), user, "posts.update")).Trace().Visible() {
		if len(entry.Context) != 0 {
			t.Fatalf("got %v, want a redacted trace to hide the granting role and its context", entry)
		}
	}
}

func TestADecisionIsRememberedPerSetOfActiveContexts(t *testing.T) {
	t.Parallel()
	client := newApp(t)
	ctx := client.Context()
	user := &User{ID: 1}
	editor := teamRole(t, ctx, 7, "editor", "posts.update")
	hold(t, ctx, user, editor)
	seven, eight, both := within(t, ctx, &Team{ID: 7}), within(t, ctx, &Team{ID: 8}), within(t, ctx, &Team{ID: 8}, &Team{ID: 7})

	if !allows(t, seven, user, "posts.update") || allows(t, eight, user, "posts.update") || !allows(t, both, user, "posts.update") {
		t.Fatal("each set of active contexts gets its own decision")
	}

	// Removing the assignment behind the package's back shows what is remembered.
	must(db.Table("model_has_roles").Delete(ctx))
	if !allows(t, within(t, ctx, &Team{ID: 7}), user, "posts.update") {
		t.Fatal("the same set of contexts is answered from memory")
	}
	if !allows(t, within(t, ctx, &Team{ID: 7}, &Team{ID: 8}), user, "posts.update") {
		t.Fatal("the order of the contexts doesn't change the set")
	}
	if allows(t, within(t, ctx, &Team{ID: 7}, &Team{ID: 9}), user, "posts.update") {
		t.Fatal("another set of contexts is decided afresh")
	}
}

func TestARecordsDeclarationIsPartOfWhatIsRemembered(t *testing.T) {
	t.Parallel()
	ctx := newApp(t).Context()
	user := &User{ID: 1}
	hold(t, ctx, user, teamRole(t, ctx, 7, "editor", "projects.update"))
	in := within(t, ctx, &Team{ID: 7})
	target := pbac.Target{Type: "project", Key: pbac.IntKey(1)}

	if !allows(t, in, user, "projects.update", target) {
		t.Fatal("undeclared: the role counts")
	}
	if allows(t, in, user, "projects.update", target.Within()) {
		t.Fatal("declared empty is not the remembered undeclared decision")
	}
	if !allows(t, in, user, "projects.update", target.Within(&Team{ID: 7})) {
		t.Fatal("declared with team 7 is not the remembered empty declaration")
	}
}

func TestNothingIsRememberedInsideATransaction(t *testing.T) {
	t.Parallel()
	ctx := within(t, newApp(t).Context(), &Team{ID: 7})
	user := &User{ID: 1}
	hold(t, ctx, user, teamRole(t, ctx, 7, "editor", "posts.update"))

	check(t, db.Transaction(ctx, func(ctx context.Context) error {
		if !allows(t, ctx, user, "posts.update") || allows(t, ctx, user, "posts.archive") {
			t.Fatal("the checks decide as outside a transaction")
		}

		// Writes behind the package's back would be hidden by anything remembered.
		must(db.Table("model_has_roles").Delete(ctx))
		must(db.Table("permissions").InsertGetID(ctx, db.Values{"name": "posts.archive"}))
		if allows(t, ctx, user, "posts.update") {
			t.Fatal("a decision is not answered from memory inside a transaction")
		}
		if decision := must(pbac.Inspect(ctx, user, "posts.archive")); decision == nil {
			t.Fatal("a permission lookup, even a miss, is not answered from memory inside a transaction")
		}

		return nil
	}))

	if allows(t, ctx, user, "posts.update") {
		t.Fatal("a decision made inside the transaction was not remembered either")
	}
}
