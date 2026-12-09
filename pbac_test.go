package pbac_test

import (
	"errors"
	"slices"
	"testing"

	"go.laravel.com/auth"
	"go.laravel.com/db"

	"github.com/kirchDev/laravel-go-pbac"
)

func TestARoleGrantsItsPermissions(t *testing.T) {
	t.Parallel()
	ctx := newApp(t).Context()
	user := &User{ID: 1}

	editor := role(t, ctx, "editor", "posts.update")
	check(t, pbac.AssignRoleIn(ctx, pbac.Global(), user, editor))

	if !allows(t, ctx, user, "posts.update") {
		t.Fatal("the editor role should grant posts.update")
	}
	if allows(t, ctx, &User{ID: 2}, "posts.update") {
		t.Fatal("a user without the role should be denied")
	}
}

func TestAnUnmanagedAbilityIsLeftUndecided(t *testing.T) {
	t.Parallel()
	ctx := newApp(t).Context()

	decision := must(pbac.Inspect(ctx, &User{ID: 1}, "unmanaged.custom"))
	if decision != nil {
		t.Fatalf("got %v, want no decision for an ability without a permission row", decision)
	}
	if allows(t, ctx, &User{ID: 1}, "unmanaged.custom") {
		t.Fatal("Allows should deny an ability PBAC doesn't manage")
	}
}

func TestAnUnmanagedAbilityIsDeniedWhenPBACManagesEverything(t *testing.T) {
	t.Parallel()
	ctx := newApp(t, withConfig(func(cfg *pbac.Config) { cfg.ManageExistingPermissionsOnly = false })).Context()

	decision := must(pbac.Inspect(ctx, &User{ID: 1}, "unmanaged.custom"))
	if decision == nil || decision.Allowed() || decision.Reason() != pbac.ReasonPermissionNotFound {
		t.Fatalf("got %v, want a denial with %s", decision, pbac.ReasonPermissionNotFound)
	}
	if got := decision.Trace().Formatted(); got != "permission_not_managed(ability=unmanaged.custom)" {
		t.Fatalf("got trace %q", got)
	}
}

func TestADecisionCarriesItsReasonAndTrace(t *testing.T) {
	t.Parallel()
	ctx := newApp(t).Context()
	user := &User{ID: 1}
	check(t, pbac.AssignRoleIn(ctx, pbac.Global(), user, role(t, ctx, "editor", "posts.update")))
	role(t, ctx, "viewer", "posts.delete")

	allowed := must(pbac.Inspect(ctx, user, "posts.update"))
	if !allowed.Allowed() || allowed.Denied() || allowed.Reason() != pbac.ReasonRolePermissionAllowed || allowed.Err() != nil {
		t.Fatalf("got %+v, want an allowed decision", allowed)
	}
	if got, want := allowed.Trace().Formatted(), "role_permission_grant(role_id=1, role=editor, context_type=, context_id=) → role_permission_query(allowed=true, targeted=false) → role_permission_allowed"; got != want {
		t.Fatalf("got trace %q, want %q", got, want)
	}

	denied := must(pbac.Inspect(ctx, user, "posts.delete", pbac.TargetOf(&Post{ID: 3})))
	if !denied.Denied() || denied.Reason() != pbac.ReasonNoMatchingRolePermission {
		t.Fatalf("got %+v, want a denial", denied)
	}
	if got, want := denied.Trace().Formatted(), "role_permission_query(allowed=false, targeted=true) → no_matching_role_permission"; got != want {
		t.Fatalf("got trace %q, want %q", got, want)
	}
	var denial *auth.Denial
	if err := denied.Err(); !errors.As(err, &denial) || denial.Message != pbac.ReasonNoMatchingRolePermission || denial.StatusCode() != 403 {
		t.Fatalf("got %v, want a 403 denial carrying the reason", err)
	}
}

func TestTargetedGrantsMatchTheMorphTypeAndKey(t *testing.T) {
	t.Parallel()
	ctx := newApp(t).Context()
	user := &User{ID: 1}
	e, r, a := &Post{ID: 1}, &Post{ID: 2}, &Post{ID: 3}

	editor := must(pbac.FindOrCreateRole(ctx, "editor_posts_e_and_r"))
	check(t, editor.GivePermissionTo(ctx, "posts.view", pbac.TargetOf(e)))
	check(t, editor.GivePermissionTo(ctx, "posts.view", pbac.TargetOf(r)))
	check(t, pbac.AssignRoleIn(ctx, pbac.Global(), user, editor))

	for _, tc := range []struct {
		target []pbac.Target
		want   bool
	}{
		{[]pbac.Target{pbac.TargetOf(e)}, true},
		{[]pbac.Target{pbac.TargetOf(r)}, true},
		{[]pbac.Target{pbac.TargetOf(a)}, false},
		{nil, false},
		{[]pbac.Target{{Type: "user", Key: pbac.IntKey(1)}}, false},
	} {
		if got := allows(t, ctx, user, "posts.view", tc.target...); got != tc.want {
			t.Errorf("posts.view on %v: got %v, want %v", tc.target, got, tc.want)
		}
	}
	if names := must(pbac.PermissionNames(ctx, user)); len(names) != 0 {
		t.Fatalf("got %v, want no untargeted permissions", names)
	}
}

func TestAGrantForEveryModelCoversEachTarget(t *testing.T) {
	t.Parallel()
	ctx := newApp(t).Context()
	user := &User{ID: 1}
	check(t, pbac.AssignRoleIn(ctx, pbac.Global(), user, role(t, ctx, "owner", "posts.view")))

	for _, post := range []*Post{{ID: 1}, {ID: 2}} {
		if !allows(t, ctx, user, "posts.view", pbac.TargetOf(post)) {
			t.Fatalf("the broad grant should cover post %d", post.ID)
		}
	}
	if names := must(pbac.PermissionNames(ctx, user)); !slices.Equal(names, []string{"posts.view"}) {
		t.Fatalf("got %v", names)
	}
}

func TestAWriteForgetsTheCachedDecisions(t *testing.T) {
	t.Parallel()
	ctx := newApp(t).Context()
	user := &User{ID: 1}
	post := pbac.TargetOf(&Post{ID: 1})
	owner := role(t, ctx, "owner")
	check(t, pbac.AssignRoleIn(ctx, pbac.Global(), user, owner))
	must(pbac.FindOrCreatePermission(ctx, "posts.view"))

	if allows(t, ctx, user, "posts.view", post) {
		t.Fatal("the role has no grant yet")
	}
	check(t, owner.GivePermissionTo(ctx, "posts.view"))
	if !allows(t, ctx, user, "posts.view", post) {
		t.Fatal("granting should forget the cached denial")
	}
	check(t, owner.RevokePermissionTo(ctx, "posts.view"))
	if allows(t, ctx, user, "posts.view", post) {
		t.Fatal("revoking should forget the cached allow")
	}
	check(t, owner.GivePermissionTo(ctx, "posts.view"))
	check(t, pbac.RemoveRoleIn(ctx, pbac.Global(), user, owner))
	if allows(t, ctx, user, "posts.view", post) {
		t.Fatal("removing the role should forget the cached allow")
	}
}

func TestARepeatedCheckIsAnsweredFromMemory(t *testing.T) {
	t.Parallel()
	ctx := newApp(t).Context()
	user := &User{ID: 1}
	check(t, pbac.AssignRoleIn(ctx, pbac.Global(), user, role(t, ctx, "editor", "posts.update")))

	if !allows(t, ctx, user, "posts.update") {
		t.Fatal("the role grants posts.update")
	}
	// A write that bypasses the package isn't seen until the cache is
	// forgotten.
	must(db.Table("model_has_roles").Delete(ctx))
	if !allows(t, ctx, user, "posts.update") {
		t.Fatal("the repeated check should come from the cache")
	}
	pbac.ForgetCached(ctx)
	if allows(t, ctx, user, "posts.update") {
		t.Fatal("ForgetCached should drop the cached decision")
	}
}

func TestAnAbilityNameWithSeparatorsDoesNotCollide(t *testing.T) {
	t.Parallel()
	ctx := newApp(t).Context()
	user := &User{ID: 1}
	check(t, pbac.AssignRoleIn(ctx, pbac.Global(), user, role(t, ctx, "editor", "a|b")))
	must(pbac.FindOrCreatePermission(ctx, "a"))

	if !allows(t, ctx, user, "a|b") {
		t.Fatal("a|b is granted")
	}
	if allows(t, ctx, user, "a", pbac.Target{Type: "b", Key: pbac.TextKey("")}) {
		t.Fatal("a on b: must not reuse the decision for a|b")
	}
}

func TestPermissionLookupsAreCachedWithinAUnitOfWork(t *testing.T) {
	t.Parallel()
	ctx := newApp(t).Context()

	if got := must(pbac.FindPermission(ctx, "posts.view")); got != nil {
		t.Fatalf("got %v, want none", got)
	}
	created := must(pbac.FindOrCreatePermission(ctx, "posts.view"))
	found := must(pbac.FindPermission(ctx, "posts.view"))
	if found == nil || found.ID != created.ID {
		t.Fatalf("got %v, want the permission created after the cached miss", found)
	}

	check(t, created.Delete(ctx))
	if got := must(pbac.FindPermission(ctx, "posts.view")); got != nil {
		t.Fatalf("got %v, want none after deleting it", got)
	}
}

func TestDeletingARoleOrPermissionCascades(t *testing.T) {
	t.Parallel()
	client := newApp(t)
	ctx := client.Context()
	user := &User{ID: 1}
	editor := role(t, ctx, "editor", "posts.update", "posts.delete")
	check(t, pbac.AssignRoleIn(ctx, pbac.Global(), user, editor))

	permission := must(pbac.FindPermission(ctx, "posts.delete"))
	check(t, permission.Delete(ctx))
	client.AssertDatabaseCount("role_has_permissions", 1)

	check(t, editor.Delete(ctx))
	client.AssertDatabaseCount("role_has_permissions", 0).AssertDatabaseCount("model_has_roles", 0)
	if allows(t, ctx, user, "posts.update") {
		t.Fatal("a deleted role grants nothing")
	}
}

func TestRoleGrantsCanBeQueriedAndRevoked(t *testing.T) {
	t.Parallel()
	client := newApp(t)
	ctx := client.Context()
	post := pbac.TargetOf(&Post{ID: 7})
	editor := role(t, ctx, "editor")

	check(t, editor.GivePermissionTo(ctx, "posts.update", post))
	check(t, editor.GivePermissionTo(ctx, "posts.update", post))
	client.AssertDatabaseCount("role_has_permissions", 1)

	if !must(editor.HasPermissionTo(ctx, "posts.update", post)) {
		t.Fatal("the targeted grant exists")
	}
	if must(editor.HasPermissionTo(ctx, "posts.update")) {
		t.Fatal("a targeted grant is not a grant for every model")
	}
	if must(editor.HasPermissionTo(ctx, "posts.missing")) {
		t.Fatal("a missing permission is never granted")
	}

	check(t, editor.RevokePermissionTo(ctx, "posts.update", post))
	check(t, editor.RevokePermissionTo(ctx, "posts.missing"))
	client.AssertDatabaseCount("role_has_permissions", 0)
	client.AssertDatabaseHas("permissions", db.Values{"name": "posts.update"})
}

func TestTimestampsAreSetOnCreate(t *testing.T) {
	t.Parallel()
	client := newApp(t).Freeze()
	ctx := client.Context()
	role(t, ctx, "editor", "posts.update")

	for _, table := range []string{"roles", "permissions"} {
		stamps := must(db.Table(table).Select("created_at").Pluck[string](ctx, "created_at"))
		if len(stamps) != 1 || stamps[0] == "" {
			t.Fatalf("%s: got %v, want a created_at", table, stamps)
		}
	}
}

func TestLastDecisionRemembersTheLatestDecidedCheck(t *testing.T) {
	t.Parallel()
	ctx := newApp(t).Context()
	user := &User{ID: 1}
	check(t, pbac.AssignRoleIn(ctx, pbac.Global(), user, role(t, ctx, "editor", "posts.update")))

	if pbac.LastDecision(ctx) != nil {
		t.Fatal("no check ran yet")
	}
	must(pbac.Inspect(ctx, user, "posts.update"))
	if got := pbac.LastDecision(ctx); got == nil || got.Reason() != pbac.ReasonRolePermissionAllowed {
		t.Fatalf("got %v", got)
	}
	must(pbac.Inspect(ctx, user, "unmanaged"))
	if got := pbac.LastDecision(ctx); got == nil || got.Reason() != pbac.ReasonRolePermissionAllowed {
		t.Fatalf("an undecided check keeps the last decision, got %v", got)
	}
}

func TestATargetCanStandInForAModel(t *testing.T) {
	t.Parallel()
	ctx := newApp(t).Context()
	holder := &pbac.Target{Type: "user", Key: pbac.IntKey(5)}
	check(t, pbac.AssignRoleIn(ctx, pbac.Global(), holder, role(t, ctx, "editor", "posts.update")))

	if !allows(t, ctx, &User{ID: 5}, "posts.update") {
		t.Fatal("the role assigned through a Target belongs to user 5")
	}
	if got := pbac.TargetOf(&Member{ID: "0190"}).String(); got != "team_member:0190" {
		t.Fatalf("got %q, want the morph name and key", got)
	}
}
