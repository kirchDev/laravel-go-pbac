package pbac_test

import (
	"context"
	"errors"
	"net/http"
	"slices"
	"sync"
	"testing"

	"go.laravel.com/db"

	"github.com/kirchDev/laravel-go-pbac"
)

func roleNames(roles []pbac.Role) []string {
	names := make([]string, len(roles))
	for i, role := range roles {
		names[i] = role.Name
	}

	return names
}

func TestARoleIsGlobalOrBelongsToOneContext(t *testing.T) {
	t.Parallel()
	client := newApp(t)
	ctx := client.Context()

	global := role(t, ctx, "owner")
	if !global.Place().IsGlobal() || global.ContextType != "" || global.ContextID != "" || global.Place().String() != "global" {
		t.Fatalf("got %+v, want a global role", global)
	}
	ofSeven := teamRole(t, ctx, 7, "owner")
	if context, ok := ofSeven.Place().Context(); !ok || context.String() != "team:7" || ofSeven.ContextType != "team" || ofSeven.ContextID != "7" {
		t.Fatalf("got %+v, want a role of team 7", ofSeven)
	}
	ofMember := must(pbac.FindOrCreateRoleIn(ctx, pbac.In(&Member{ID: "0190c3e2-7b3a-7cc0-8f00-000000000001"}), "owner"))
	if ofMember.Place().String() != "team_member:0190c3e2-7b3a-7cc0-8f00-000000000001" {
		t.Fatalf("got %+v, want the context's key stored as text", ofMember)
	}

	// A name is unique within a place, not across places.
	if again := teamRole(t, ctx, 7, "owner"); again != ofSeven {
		t.Fatalf("got %+v, want %+v", again, ofSeven)
	}
	if again := role(t, ctx, "owner"); again != global {
		t.Fatalf("got %+v, want %+v", again, global)
	}
	if teamRole(t, ctx, 8, "owner").ID == ofSeven.ID {
		t.Fatal("team 8 gets an owner of its own")
	}
	client.AssertDatabaseCount("roles", 4)

	if found := must(pbac.FindRoleIn(ctx, pbac.In(&Team{ID: 7}), pbac.Named("owner"))); found != ofSeven {
		t.Fatalf("got %+v, want the role as it was created", found)
	}

	permission := must(pbac.FindOrCreatePermission(ctx, "posts.view"))
	if again := must(pbac.FindOrCreatePermission(ctx, "posts.view")); again != permission {
		t.Fatalf("got %v, want %v", again, permission)
	}
	client.AssertDatabaseCount("permissions", 1)
}

func TestTheSchemaKeepsRoleNamesUniqueWithinAPlace(t *testing.T) {
	t.Parallel()
	ctx := newApp(t).Context()
	role(t, ctx, "owner")
	teamRole(t, ctx, 7, "owner")

	for name, row := range map[string]db.Values{
		"a second global owner":     {"name": "owner"},
		"a second owner of team 7":  {"name": "owner", "context_type": "team", "context_id": "7"},
		"a context without its key": {"name": "half", "context_type": "team"},
	} {
		if err := db.Table("roles").Insert(ctx, row); err == nil {
			t.Errorf("%s: the schema accepted it", name)
		}
	}
	check(t, db.Table("roles").Insert(ctx, db.Values{"name": "owner", "context_type": "Team", "context_id": "7"}))
}

func TestRolesAreAssignedRemovedAndSyncedInOnePlace(t *testing.T) {
	t.Parallel()
	client := newApp(t)
	ctx := client.Context()
	user := &User{ID: 1}
	a, b, c := role(t, ctx, "a"), role(t, ctx, "b"), role(t, ctx, "c")
	global := pbac.Global()

	check(t, pbac.AssignRoleIn(ctx, global, user))
	client.AssertDatabaseCount("model_has_roles", 0)

	check(t, pbac.AssignRoleIn(ctx, global, user, a, b, a, pbac.Named("b"), pbac.RoleKey(a.ID)))
	if got := roleNames(must(pbac.Roles(ctx, user))); !slices.Equal(got, []string{"a", "b"}) {
		t.Fatalf("got %v, want a and b once each", got)
	}
	check(t, pbac.AssignRoleIn(ctx, global, user, a))
	client.AssertDatabaseCount("model_has_roles", 2)

	check(t, pbac.RemoveRoleIn(ctx, global, user, a, c))
	check(t, pbac.RemoveRoleIn(ctx, global, user))
	if got := roleNames(must(pbac.Roles(ctx, user))); !slices.Equal(got, []string{"b"}) {
		t.Fatalf("got %v", got)
	}

	check(t, pbac.SyncRolesIn(ctx, global, user, a, c))
	if got := roleNames(must(pbac.Roles(ctx, user))); !slices.Equal(got, []string{"a", "c"}) {
		t.Fatalf("got %v, want sync to drop b", got)
	}
	check(t, pbac.SyncRolesIn(ctx, global, user))
	if got := must(pbac.Roles(ctx, user)); len(got) != 0 {
		t.Fatalf("got %v, want an empty sync to drop every global role", got)
	}
}

func TestWithOneActiveContextTheCallWorksThere(t *testing.T) {
	t.Parallel()
	ctx := newApp(t).Context()
	user := &User{ID: 1}
	role(t, ctx, "editor")
	editor := teamRole(t, ctx, 7, "editor")
	viewer := teamRole(t, ctx, 7, "viewer")
	in := within(t, ctx, &Team{ID: 7})

	check(t, pbac.AssignRole(in, user, pbac.Named("editor")))
	roles := must(pbac.Roles(ctx, user))
	if len(roles) != 1 || roles[0] != editor {
		t.Fatalf("got %+v, want team 7's editor, not the global one", roles)
	}
	if !must(pbac.HasRole(in, user, pbac.Named("editor"))) || must(pbac.HasRole(in, user, viewer)) {
		t.Fatal("HasRole asks in the one active context")
	}
	if found := must(pbac.FindRole(in, pbac.Named("viewer"))); found != viewer {
		t.Fatalf("got %+v, want team 7's viewer", found)
	}

	check(t, pbac.SyncRoles(in, user, viewer))
	if got := roleNames(must(pbac.Roles(ctx, user))); !slices.Equal(got, []string{"viewer"}) {
		t.Fatalf("got %v", got)
	}
	check(t, pbac.RemoveRole(in, user, viewer))
	if got := must(pbac.Roles(ctx, user)); len(got) != 0 {
		t.Fatalf("got %v", got)
	}
}

func TestWithoutOnePlaceAChangeIsRefusedBeforeItWrites(t *testing.T) {
	t.Parallel()
	client := newApp(t)
	ctx := client.Context()
	user := &User{ID: 1}
	global := role(t, ctx, "editor")
	editor := teamRole(t, ctx, 7, "editor")
	hold(t, ctx, user, global, editor)
	client.AssertDatabaseCount("pbac_assignment_locks", 1)
	must(db.Table("pbac_assignment_locks").Delete(ctx))

	for name, in := range map[string]context.Context{
		"no active context":       ctx,
		"several active contexts": within(t, ctx, &Team{ID: 7}, &Team{ID: 8}),
	} {
		for call, change := range map[string]func() error{
			"assign": func() error { return pbac.AssignRole(in, user, pbac.Named("editor")) },
			"remove": func() error { return pbac.RemoveRole(in, user, pbac.Named("editor")) },
			"sync":   func() error { return pbac.SyncRoles(in, user) },
			"find":   func() error { _, err := pbac.FindRole(in, pbac.Named("editor")); return err },
		} {
			var required *pbac.PlaceRequiredError
			if err := change(); !errors.As(err, &required) || required.StatusCode() != http.StatusInternalServerError {
				t.Errorf("%s, %s: got %v, want a place-required error", name, call, err)
			}
		}
		if must(pbac.HasRole(in, user, pbac.Named("editor"))) || must(pbac.HasRole(in, user, global)) {
			t.Errorf("%s: HasRole reports false, and never falls back to the global roles", name)
		}
	}
	client.AssertDatabaseCount("model_has_roles", 2)
	client.AssertDatabaseCount("pbac_assignment_locks", 0)

	if err := pbac.AssignRoleIn(ctx, pbac.Place{}, user, global); err == nil {
		t.Fatal("the zero place names no place")
	}
	var invalid *pbac.InvalidContextError
	if err := pbac.AssignRoleIn(ctx, pbac.In(&Team{}), user, global); !errors.As(err, &invalid) {
		t.Fatalf("got %v, want an invalid-context error for a context without a key", err)
	}
}

func TestWithSeveralActiveContextsTheCallerNamesThePlace(t *testing.T) {
	t.Parallel()
	ctx := newApp(t).Context()
	user := &User{ID: 1}
	editor := teamRole(t, ctx, 8, "editor")
	in := within(t, ctx, &Team{ID: 7}, &Team{ID: 8})

	check(t, pbac.AssignRoleIn(in, pbac.In(&Team{ID: 8}), user, pbac.Named("editor")))
	if !must(pbac.HasRoleIn(in, pbac.In(&Team{ID: 8}), user, editor)) || must(pbac.HasRoleIn(in, pbac.In(&Team{ID: 7}), user, editor)) {
		t.Fatal("the role is held in team 8 only")
	}
	if must(pbac.HasRoleIn(in, pbac.Global(), user, pbac.Named("editor"))) {
		t.Fatal("no global editor exists, so none is held")
	}
}

func TestNamesKeysAndRolesAreCheckedAgainstThePlace(t *testing.T) {
	t.Parallel()
	client := newApp(t)
	ctx := client.Context()
	user := &User{ID: 1}
	global := role(t, ctx, "support")
	ofEight := teamRole(t, ctx, 8, "owner")
	seven := pbac.In(&Team{ID: 7})

	for name, ref := range map[string]pbac.RoleRef{
		"a name of another place":  pbac.Named("owner"),
		"a key of another place":   pbac.RoleKey(ofEight.ID),
		"a role of another place":  ofEight,
		"a global role":            global,
		"the key of a global role": pbac.RoleKey(global.ID),
		"an unknown key":           pbac.RoleKey(999),
	} {
		var notFound *pbac.RoleNotFoundError
		for call, err := range map[string]error{
			"assign": pbac.AssignRoleIn(ctx, seven, user, ref),
			"remove": pbac.RemoveRoleIn(ctx, seven, user, ref),
			"sync":   pbac.SyncRolesIn(ctx, seven, user, ref),
		} {
			if !errors.As(err, &notFound) || notFound.StatusCode() != http.StatusNotFound || notFound.Scope != "team:7" {
				t.Errorf("%s, %s: got %v, want a not-found error for team 7", name, call, err)
			}
		}
		if must(pbac.HasRoleIn(ctx, seven, user, ref)) {
			t.Errorf("%s: a role that isn't in the place isn't held there", name)
		}
	}
	client.AssertDatabaseCount("model_has_roles", 0)

	_, err := pbac.FindRoleIn(ctx, pbac.Global(), pbac.Named("owner"))
	if err == nil || err.Error() != "Role [owner] not found (global)." {
		t.Fatalf("got %v", err)
	}
	if _, err := pbac.FindRoleIn(ctx, seven, pbac.RoleKey(ofEight.ID)); err == nil || err.Error() != "Role ["+ofEight.ID.String()+"] not found (team:7)." {
		t.Fatalf("got %v", err)
	}
}

func TestAFailedLookupLeavesTheRolesAsTheyWere(t *testing.T) {
	t.Parallel()
	client := newApp(t)
	ctx := client.Context()
	user := &User{ID: 1}
	a, b := role(t, ctx, "a"), role(t, ctx, "b")
	hold(t, ctx, user, a)

	var notFound *pbac.RoleNotFoundError
	if err := pbac.AssignRoleIn(ctx, pbac.Global(), user, b, pbac.Named("missing")); !errors.As(err, &notFound) {
		t.Fatalf("got %v, want a not-found error", err)
	}
	if err := pbac.SyncRolesIn(ctx, pbac.Global(), user, b, pbac.Named("missing")); !errors.As(err, &notFound) {
		t.Fatalf("got %v, want a not-found error", err)
	}
	if got := roleNames(must(pbac.Roles(ctx, user))); !slices.Equal(got, []string{"a"}) {
		t.Fatalf("got %v, want no partial set of roles", got)
	}
}

func TestSyncReplacesOnlyTheRolesOfItsPlace(t *testing.T) {
	t.Parallel()
	ctx := newApp(t).Context()
	user := &User{ID: 1}
	editor, viewer := teamRole(t, ctx, 7, "editor"), teamRole(t, ctx, 7, "viewer")
	owner := teamRole(t, ctx, 8, "owner")
	support := role(t, ctx, "support")
	hold(t, ctx, user, editor, owner, support)
	seven := pbac.In(&Team{ID: 7})

	check(t, pbac.SyncRolesIn(ctx, seven, user, viewer))
	if got := roleNames(must(pbac.Roles(ctx, user))); !slices.Equal(got, []string{"owner", "support", "viewer"}) {
		t.Fatalf("after syncing team 7 got %v", got)
	}

	check(t, pbac.SyncRolesIn(ctx, seven, user))
	if got := roleNames(must(pbac.Roles(ctx, user))); !slices.Equal(got, []string{"owner", "support"}) {
		t.Fatalf("after clearing team 7 got %v", got)
	}

	check(t, pbac.SyncRolesIn(ctx, pbac.Global(), user))
	if got := roleNames(must(pbac.Roles(ctx, user))); !slices.Equal(got, []string{"owner"}) {
		t.Fatalf("after clearing the global roles got %v", got)
	}
}

func TestAChangeLocksItsHolderAndNotTheHoldersRow(t *testing.T) {
	t.Parallel()
	client := newApp(t)
	ctx := client.Context()
	editor := role(t, ctx, "editor")

	check(t, pbac.AssignRoleIn(ctx, pbac.Global(), &User{ID: 1}, editor))
	check(t, pbac.SyncRolesIn(ctx, pbac.Global(), &User{ID: 1}, editor))
	check(t, pbac.AssignRoleIn(ctx, pbac.Global(), &pbac.Target{Type: "team_member", Key: pbac.TextKey("a b")}, editor))

	// The lowercase hex SHA-256 of the morph type, one NUL byte and the key as text.
	client.AssertDatabaseHas("pbac_assignment_locks", db.Values{"holder": "0a57baf8f06db1496cc56e6a5443d4d34975dc8b8456c4091b8ce45eeb2d6e47"})
	client.AssertDatabaseHas("pbac_assignment_locks", db.Values{"holder": "757bef5729184da77cb89e7ea0fa46559417726aaf1a31d83ed119c285692545"})
	client.AssertDatabaseCount("pbac_assignment_locks", 2)
}

func TestConcurrentChangesOfOneHolderLeaveNoPartialSet(t *testing.T) {
	t.Parallel()
	ctx := newApp(t).Context()
	user := &User{ID: 1}
	a, b, c, d := role(t, ctx, "a"), role(t, ctx, "b"), role(t, ctx, "c"), role(t, ctx, "d")

	var wait sync.WaitGroup
	for range 4 {
		for _, set := range [][]pbac.RoleRef{{a, b}, {c, d}} {
			wait.Go(func() {
				if err := pbac.SyncRolesIn(db.Concurrent(ctx), pbac.Global(), user, set...); err != nil {
					t.Error(err)
				}
			})
		}
	}
	wait.Wait()

	got := roleNames(must(pbac.Roles(ctx, user)))
	if !slices.Equal(got, []string{"a", "b"}) && !slices.Equal(got, []string{"c", "d"}) {
		t.Fatalf("got %v, want one of the two sets, whole", got)
	}
}

func TestHasRoleTreatsAnUnknownRoleAsNotHeld(t *testing.T) {
	t.Parallel()
	ctx := newApp(t).Context()
	user := &User{ID: 1}
	hold(t, ctx, user, role(t, ctx, "superadmin"))

	if !must(pbac.HasRoleIn(ctx, pbac.Global(), user, pbac.Named("superadmin"))) {
		t.Fatal("the user holds the global role")
	}
	if must(pbac.HasRoleIn(ctx, pbac.Global(), user, pbac.Named("missing"))) {
		t.Fatal("a missing role is never held")
	}
	if must(pbac.HasRoleIn(ctx, pbac.Global(), &User{ID: 2}, pbac.Named("superadmin"))) {
		t.Fatal("another user doesn't hold it")
	}
}

func TestPermissionNamesFollowTheActiveContexts(t *testing.T) {
	t.Parallel()
	ctx := newApp(t).Context()
	user := &User{ID: 1}
	hold(t, ctx, user, role(t, ctx, "support", "tickets.view"), teamRole(t, ctx, 7, "editor", "posts.update"),
		teamRole(t, ctx, 8, "owner", "posts.delete"))

	if got := must(pbac.PermissionNames(ctx, user)); !slices.Equal(got, []string{"tickets.view"}) {
		t.Fatalf("got %v, want the global role's permissions only", got)
	}
	if got := must(pbac.PermissionNames(within(t, ctx, &Team{ID: 7}), user)); !slices.Equal(got, []string{"posts.update", "tickets.view"}) {
		t.Fatalf("got %v, want team 7's permissions beside the global ones", got)
	}
}
