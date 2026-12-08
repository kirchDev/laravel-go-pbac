package pbac_test

import (
	"errors"
	"net/http"
	"slices"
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

func TestRolesAreAssignedRemovedAndSyncedInBulk(t *testing.T) {
	t.Parallel()
	client := newApp(t)
	ctx := client.Context()
	user := &User{ID: 1}
	a, b, c := role(t, ctx, "a"), role(t, ctx, "b"), role(t, ctx, "c")

	check(t, pbac.AssignRole(ctx, user))
	client.AssertDatabaseCount("model_has_roles", 0)

	check(t, pbac.AssignRole(ctx, user, a, b, a, pbac.Named("b")))
	if got := roleNames(must(pbac.Roles(ctx, user))); !slices.Equal(got, []string{"a", "b"}) {
		t.Fatalf("got %v, want a and b once each", got)
	}
	check(t, pbac.AssignRole(ctx, user, a))
	client.AssertDatabaseCount("model_has_roles", 2)

	check(t, pbac.RemoveRole(ctx, user, a, c))
	check(t, pbac.RemoveRole(ctx, user))
	if got := roleNames(must(pbac.Roles(ctx, user))); !slices.Equal(got, []string{"b"}) {
		t.Fatalf("got %v", got)
	}

	check(t, pbac.SyncRoles(pbac.WithOrganisation(ctx, 1), user, a, c))
	if got := roleNames(must(pbac.Roles(ctx, user))); !slices.Equal(got, []string{"a", "c"}) {
		t.Fatalf("got %v, want sync to drop b", got)
	}
	check(t, pbac.SyncRoles(ctx, user))
	if got := must(pbac.Roles(ctx, user)); len(got) != 0 {
		t.Fatalf("got %v, want an empty sync to drop every role", got)
	}
}

func TestSyncRolesReplacesOnlyTheActiveOrganisationsRoles(t *testing.T) {
	t.Parallel()
	ctx := newApp(t, withOrganisations).Context()
	user := &User{ID: 1}
	editor := must(pbac.FindOrCreateOrganisationRole(ctx, 1, "editor"))
	viewer := must(pbac.FindOrCreateOrganisationRole(ctx, 1, "viewer"))
	owner := must(pbac.FindOrCreateOrganisationRole(ctx, 2, "owner"))
	check(t, pbac.AssignRole(ctx, user, editor, owner, role(t, ctx, "support")))

	inOne := pbac.WithOrganisation(ctx, 1)
	check(t, pbac.SyncRoles(inOne, user, viewer))
	if got := roleNames(must(pbac.Roles(ctx, user))); !slices.Equal(got, []string{"owner", "support", "viewer"}) {
		t.Fatalf("after scoped sync got %v", got)
	}

	auditor := must(pbac.FindOrCreateOrganisationRole(ctx, 2, "auditor"))
	role(t, ctx, "admin")
	check(t, pbac.SyncRoles(inOne, user, viewer, owner, pbac.RoleKey(auditor.ID), pbac.Global("admin")))
	if got := roleNames(must(pbac.Roles(ctx, user))); !slices.Equal(got, []string{"owner", "support", "viewer"}) {
		t.Fatalf("after passing out-of-scope roles got %v", got)
	}

	check(t, pbac.SyncRoles(inOne, user))
	if got := roleNames(must(pbac.Roles(ctx, user))); !slices.Equal(got, []string{"owner", "support"}) {
		t.Fatalf("after clearing organisation 1 got %v", got)
	}

	check(t, pbac.SyncRoles(pbac.WithoutOrganisation(inOne), user, editor, auditor))
	if got := roleNames(must(pbac.Roles(ctx, user))); !slices.Equal(got, []string{"auditor", "editor"}) {
		t.Fatalf("after unscoped sync got %v", got)
	}
}

func TestAFailedLookupWritesNothing(t *testing.T) {
	t.Parallel()
	client := newApp(t)
	ctx := client.Context()
	user := &User{ID: 1}
	role(t, ctx, "a")

	err := pbac.AssignRole(ctx, user, pbac.Named("a"), pbac.Named("missing"))
	var notFound *pbac.RoleNotFoundError
	if !errors.As(err, &notFound) || notFound.StatusCode() != http.StatusNotFound {
		t.Fatalf("got %v, want a 404 not-found error", err)
	}
	client.AssertDatabaseCount("model_has_roles", 0)

	_, err = pbac.FindRole(ctx, pbac.RoleKey(999))
	if !errors.As(err, &notFound) {
		t.Fatalf("got %v, want a not-found error for an unknown key", err)
	}
	found := must(pbac.FindRole(ctx, pbac.RoleKey(must(pbac.FindRole(ctx, pbac.Named("a"))).ID)))
	if found.Name != "a" {
		t.Fatalf("got %v", found)
	}
}

func TestNamedNeverFallsBackAcrossScopes(t *testing.T) {
	t.Parallel()
	ctx := newApp(t, withOrganisations).Context()
	user := &User{ID: 1}
	globalOwner := role(t, ctx, "owner")
	orgOwner := must(pbac.FindOrCreateOrganisationRole(ctx, 1, "owner"))
	role(t, ctx, "superadmin")
	must(pbac.FindOrCreateOrganisationRole(ctx, 2, "billing"))

	// Outside an organisation, a lookup by name refuses to guess.
	err := pbac.AssignRole(ctx, user, pbac.Named("owner"))
	var noOrganisation *pbac.NoActiveOrganisationError
	if !errors.As(err, &noOrganisation) || noOrganisation.StatusCode() != http.StatusInternalServerError {
		t.Fatalf("got %v, want a no-active-organisation error", err)
	}

	inOne := pbac.WithOrganisation(ctx, 1)
	// Inside organisation 1, the organisation's row wins over the global one.
	if found := must(pbac.FindRole(inOne, pbac.Named("owner"))); found.ID != orgOwner.ID {
		t.Fatalf("got %v, want organisation 1's owner", found)
	}
	// A global role is invisible to Named inside an organisation …
	_, err = pbac.FindRole(inOne, pbac.Named("superadmin"))
	var notFound *pbac.RoleNotFoundError
	if !errors.As(err, &notFound) || err.Error() != "Role [superadmin] not found (organisation: 1)." {
		t.Fatalf("got %v", err)
	}
	// … and so is another organisation's role.
	if _, err := pbac.FindRole(inOne, pbac.Named("billing")); !errors.As(err, &notFound) {
		t.Fatalf("got %v, want organisation 2's role to stay invisible", err)
	}
	// Global finds the global role, whatever organisation is active.
	if found := must(pbac.FindRole(inOne, pbac.Global("owner"))); found.ID != globalOwner.ID || !found.OrganisationID.IsZero() {
		t.Fatalf("got %v, want the global owner", found)
	}
	if _, err := pbac.FindRole(ctx, pbac.Global("billing")); err == nil || err.Error() != "Role [billing] not found (organisation: global)." {
		t.Fatalf("got %v", err)
	}

	check(t, pbac.AssignRole(inOne, user, pbac.Named("owner"), pbac.Global("superadmin")))
	roles := must(pbac.Roles(ctx, user))
	if got := roleNames(roles); !slices.Equal(got, []string{"owner", "superadmin"}) || roles[0].OrganisationID.String() != "1" {
		t.Fatalf("got %+v", roles)
	}
}

func TestHasRoleTreatsAnUnknownRoleAsNotHeld(t *testing.T) {
	t.Parallel()
	ctx := newApp(t, withOrganisations).Context()
	user := &User{ID: 1}
	check(t, pbac.AssignRole(ctx, user, role(t, ctx, "superadmin")))

	if !must(pbac.HasRole(ctx, user, pbac.Global("superadmin"))) {
		t.Fatal("the user holds the global role")
	}
	if must(pbac.HasRole(ctx, user, pbac.Named("superadmin"))) {
		t.Fatal("outside an organisation, Named can't resolve and the role isn't held")
	}
	if must(pbac.HasRole(ctx, user, pbac.Global("missing"))) {
		t.Fatal("a missing role is never held")
	}
	if must(pbac.HasRole(ctx, &User{ID: 2}, pbac.Global("superadmin"))) {
		t.Fatal("another user doesn't hold it")
	}
}

func TestFindOrCreateReturnsTheExistingRow(t *testing.T) {
	t.Parallel()
	client := newApp(t, withOrganisations)
	ctx := client.Context()

	first := role(t, ctx, "owner")
	if again := role(t, ctx, "owner"); again.ID != first.ID {
		t.Fatalf("got %v, want %v", again, first)
	}
	inOne := must(pbac.FindOrCreateOrganisationRole(ctx, 1, "owner"))
	if inOne.ID == first.ID || inOne.OrganisationID.String() != "1" {
		t.Fatalf("got %v, want a role of organisation 1", inOne)
	}
	client.AssertDatabaseCount("roles", 2)

	permission := must(pbac.FindOrCreatePermission(ctx, "posts.view"))
	if again := must(pbac.FindOrCreatePermission(ctx, "posts.view")); again != permission {
		t.Fatalf("got %v, want %v", again, permission)
	}
	client.AssertDatabaseCount("permissions", 1)
}

func TestTheSchemaRejectsDuplicateGlobalRoles(t *testing.T) {
	t.Parallel()
	ctx := newApp(t, withOrganisations).Context()
	role(t, ctx, "owner")

	err := db.Table("roles").Insert(ctx, db.Values{"name": "owner", "organisation_id": nil})
	if !db.IsUniqueViolation(err) {
		t.Fatalf("got %v, want a unique violation for a second global owner", err)
	}
}
