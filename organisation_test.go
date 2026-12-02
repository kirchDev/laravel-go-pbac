package pbac_test

import (
	"context"
	"errors"
	"slices"
	"testing"

	"github.com/kirchDev/laravel-go-pbac"
)

func TestGlobalAndOrganisationRolesApplyInTheirScope(t *testing.T) {
	t.Parallel()
	ctx := newApp(t, withOrganisations).Context()
	user := &User{ID: 1}

	superadmin := role(t, ctx, "superadmin", "support_panel.access")
	ownerA := must(pbac.FindOrCreateOrganisationRole(ctx, 1, "owner"))
	check(t, ownerA.GivePermissionTo(ctx, "organisation.members.invite"))
	check(t, pbac.AssignRole(ctx, user, superadmin, ownerA))

	inOne := pbac.WithOrganisation(ctx, 1)
	if !allows(t, inOne, user, "support_panel.access") || !allows(t, inOne, user, "organisation.members.invite") {
		t.Fatal("organisation 1 sees the global and its own roles")
	}
	if names := must(pbac.PermissionNames(inOne, user)); !slices.Equal(names, []string{"organisation.members.invite", "support_panel.access"}) {
		t.Fatalf("got %v", names)
	}

	for name, scoped := range map[string]context.Context{
		"organisation 2":       pbac.WithOrganisation(ctx, 2),
		"no organisation":      ctx,
		"without organisation": pbac.WithoutOrganisation(inOne),
	} {
		if !allows(t, scoped, user, "support_panel.access") {
			t.Errorf("%s: the global role applies everywhere", name)
		}
		if allows(t, scoped, user, "organisation.members.invite") {
			t.Errorf("%s: organisation 1's role must not apply", name)
		}
		if names := must(pbac.PermissionNames(scoped, user)); !slices.Equal(names, []string{"support_panel.access"}) {
			t.Errorf("%s: got %v", name, names)
		}
	}
}

func TestTheOrganisationScopeNestsAndUnwinds(t *testing.T) {
	t.Parallel()
	ctx := newApp(t, withOrganisations).Context()

	if _, ok := pbac.CurrentOrganisation(ctx); ok {
		t.Fatal("no organisation is active by default")
	}
	outer := pbac.WithOrganisation(ctx, 1)
	inner := pbac.WithOrganisation(outer, "org-2")
	without := pbac.WithoutOrganisation(inner)

	for _, tc := range []struct {
		ctx  context.Context
		want string
		ok   bool
	}{
		{outer, "1", true},
		{inner, "org-2", true},
		{without, "", false},
		{pbac.WithOrganisation(ctx, nil), "", false},
	} {
		got, ok := pbac.CurrentOrganisation(tc.ctx)
		if got.String() != tc.want || ok != tc.ok {
			t.Errorf("got %q, %v; want %q, %v", got, ok, tc.want, tc.ok)
		}
	}
	if got, _ := pbac.CurrentOrganisation(outer); got.String() != "1" {
		t.Fatal("an inner scope never changes the outer one")
	}
}

func TestADecisionIsNeverReusedAcrossOrganisations(t *testing.T) {
	t.Parallel()
	ctx := newApp(t, withOrganisations).Context()
	user := &User{ID: 1}
	owner := must(pbac.FindOrCreateOrganisationRole(ctx, 1, "owner"))
	check(t, owner.GivePermissionTo(ctx, "projects.view"))
	check(t, pbac.AssignRole(ctx, user, owner))

	if !allows(t, pbac.WithOrganisation(ctx, 1), user, "projects.view") {
		t.Fatal("allowed in organisation 1")
	}
	if allows(t, pbac.WithOrganisation(ctx, 2), user, "projects.view") {
		t.Fatal("organisation 2 must not reuse organisation 1's decision")
	}
}

func TestAResolverSuppliesTheOrganisationOfAnUnscopedContext(t *testing.T) {
	t.Parallel()
	type tenantKey struct{}
	ctx := newApp(t, withConfig(func(cfg *pbac.Config) {
		cfg.OrganisationEnabled = true
		cfg.ResolveOrganisation = func(ctx context.Context) (any, bool) {
			tenant, ok := ctx.Value(tenantKey{}).(int64)

			return tenant, ok
		}
	})).Context()
	user := &User{ID: 1}
	owner := must(pbac.FindOrCreateOrganisationRole(ctx, int64(3), "owner"))
	check(t, owner.GivePermissionTo(ctx, "projects.view"))
	check(t, pbac.AssignRole(ctx, user, owner))

	tenant := context.WithValue(ctx, tenantKey{}, int64(3))
	if got, ok := pbac.CurrentOrganisation(tenant); !ok || got.String() != "3" {
		t.Fatalf("got %v, %v; want the resolver's organisation", got, ok)
	}
	if !allows(t, tenant, user, "projects.view") {
		t.Fatal("the resolved organisation's role applies")
	}
	if allows(t, pbac.WithoutOrganisation(tenant), user, "projects.view") {
		t.Fatal("WithoutOrganisation wins over the resolver")
	}
	if allows(t, ctx, user, "projects.view") {
		t.Fatal("no organisation when the resolver finds none")
	}
}

func TestOrganisationsDisabledIgnoreTheScope(t *testing.T) {
	t.Parallel()
	ctx := newApp(t).Context()
	user := &User{ID: 1}

	owner := must(pbac.FindOrCreateOrganisationRole(ctx, 1, "owner"))
	if !owner.OrganisationID.IsZero() {
		t.Fatal("roles have no organisation while organisations are disabled")
	}
	check(t, owner.GivePermissionTo(ctx, "projects.view"))
	check(t, pbac.AssignRole(ctx, user, pbac.Named("owner")))

	if !allows(t, pbac.WithOrganisation(ctx, 2), user, "projects.view") {
		t.Fatal("the organisation scope doesn't filter roles while disabled")
	}
	_, err := pbac.FindRole(ctx, pbac.Named("missing"))
	var notFound *pbac.RoleNotFoundError
	if !errors.As(err, &notFound) || err.Error() != "Role [missing] not found." {
		t.Fatalf("got %v, want a not-found error without a scope", err)
	}
}

type organisationJob struct {
	OrganisationID int64
	User           User
}

func (j organisationJob) Handle(ctx context.Context) (bool, error) {
	return pbac.Allows(pbac.WithOrganisation(ctx, j.OrganisationID), &j.User, "reports.export")
}

func TestWorkOutsideARequestScopesItself(t *testing.T) {
	t.Parallel()
	ctx := newApp(t, withOrganisations).Context()
	user := User{ID: 1}
	analyst := must(pbac.FindOrCreateOrganisationRole(ctx, 9, "analyst"))
	check(t, analyst.GivePermissionTo(ctx, "reports.export"))
	check(t, pbac.AssignRole(ctx, &user, analyst))

	if !must(organisationJob{OrganisationID: 9, User: user}.Handle(ctx)) {
		t.Fatal("the job's organisation applies")
	}
	if must(organisationJob{OrganisationID: 8, User: user}.Handle(ctx)) {
		t.Fatal("another organisation's job is denied")
	}
	if _, ok := pbac.CurrentOrganisation(ctx); ok {
		t.Fatal("the job's scope never leaks into the caller's context")
	}
}
