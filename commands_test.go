package pbac_test

import (
	"slices"
	"testing"

	"go.laravel.com/db"
	"go.laravel.com/laraveltest"

	"github.com/kirchDev/laravel-go-pbac"
)

func TestAssignAndRevokeAGlobalRole(t *testing.T) {
	t.Parallel()
	client := newApp(t, withOrganisations)
	ctx := client.Context()
	role(t, ctx, "superadmin")

	client.Command("pbac:role:assign --global 1 superadmin").
		AssertSuccessful().
		AssertOutputContains("superadmin").
		AssertOutputContains("global")
	if !must(pbac.HasRole(ctx, &User{ID: 1}, pbac.Global("superadmin"))) {
		t.Fatal("user 1 holds superadmin")
	}

	client.Command("pbac:role:revoke --global 1 superadmin").
		AssertSuccessful().
		AssertErrorOutputContains("No roles assigned.")
	client.AssertDatabaseCount("model_has_roles", 0)
}

func TestAssignAnOrganisationRoleToAnotherMorphType(t *testing.T) {
	t.Parallel()
	client := newApp(t, withOrganisations)
	ctx := client.Context()
	owner := must(pbac.FindOrCreateOrganisationRole(ctx, 42, "owner"))
	role(t, ctx, "owner")

	client.Command("pbac:role:assign --organisation=42 --type=member 7 owner").
		AssertSuccessful().
		AssertOutputContains("42")

	client.AssertDatabaseHas("model_has_roles", db.Values{"role_id": must(owner.ID.Value()), "model_type": "member", "model_id": 7})
	client.AssertDatabaseCount("model_has_roles", 1)
}

func TestRevokingAnOrganisationRoleKeepsTheGlobalOne(t *testing.T) {
	t.Parallel()
	client := newApp(t, withOrganisations)
	ctx := client.Context()
	user := &User{ID: 1}
	globalOwner := role(t, ctx, "owner")
	orgOwner := must(pbac.FindOrCreateOrganisationRole(ctx, 3, "owner"))
	check(t, pbac.AssignRole(ctx, user, globalOwner, orgOwner))

	client.Command("pbac:role:revoke --organisation=3 1 owner").
		AssertSuccessful().
		AssertOutputContains("global")

	roles := must(pbac.Roles(ctx, user))
	if len(roles) != 1 || roles[0].ID != globalOwner.ID {
		t.Fatalf("got %v, want only the global owner left", roles)
	}
}

func TestTheScopeIsNeverInferred(t *testing.T) {
	t.Parallel()
	client := newApp(t, withOrganisations)
	role(t, client.Context(), "superadmin")

	client.Command("pbac:role:assign 1 superadmin").
		AssertFailed().
		AssertErrorOutputContains("A scope is required")
	client.Command("pbac:role:assign --global --organisation=1 1 superadmin").
		AssertFailed().
		AssertErrorOutputContains("not both")
	client.AssertDatabaseCount("model_has_roles", 0)
}

func TestScopeFlagsAreRefusedWhileOrganisationsAreDisabled(t *testing.T) {
	t.Parallel()
	client := newApp(t)
	role(t, client.Context(), "editor")

	client.Command("pbac:role:assign --global 1 editor").
		AssertFailed().
		AssertErrorOutputContains("Organisations are disabled")
	client.Command("pbac:role:assign --organisation=1 1 editor").AssertFailed()

	client.Command("pbac:role:assign 1 editor").
		AssertSuccessful().
		AssertOutputContains("editor").
		AssertOutputMissing("global")
}

func TestAMissingRoleFailsCleanly(t *testing.T) {
	t.Parallel()
	client := newApp(t, withOrganisations)
	role(t, client.Context(), "owner")

	client.Command("pbac:role:assign --organisation=9 1 owner").
		AssertFailed().
		AssertErrorOutputContains("Role [owner] not found (organisation: 9).")
	client.Command("pbac:role:assign 1").AssertExitCode(2)
}

func TestTheDefaultMorphComesFromTheEnvironment(t *testing.T) {
	t.Parallel()
	client := newApp(t, laraveltest.Env(map[string]string{"PBAC_DEFAULT_MORPH": "account"}))
	role(t, client.Context(), "editor")

	client.Command("pbac:role:assign 5 editor").AssertSuccessful()
	client.AssertDatabaseHas("model_has_roles", db.Values{"model_type": "account", "model_id": 5})
}

func TestTextKeysAreTakenFromTheCommandLine(t *testing.T) {
	t.Parallel()
	client := newApp(t, withConfig(func(cfg *pbac.Config) { cfg.Keys.ModelMorph = pbac.KeyUUID }))
	ctx := client.Context()
	role(t, ctx, "editor")

	client.Command("pbac:role:assign 0190c3e2-7b3a-7cc0-8f00-000000000001 editor").AssertSuccessful()
	names := roleNames(must(pbac.Roles(ctx, &pbac.Target{Type: "user", Key: pbac.TextKey("0190c3e2-7b3a-7cc0-8f00-000000000001")})))
	if !slices.Equal(names, []string{"editor"}) {
		t.Fatalf("got %v", names)
	}
}
