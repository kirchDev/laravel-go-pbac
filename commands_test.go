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
	client := newApp(t)
	ctx := client.Context()
	role(t, ctx, "superadmin")
	teamRole(t, ctx, 7, "superadmin")

	client.Command("pbac:role:assign --global 1 superadmin").
		AssertSuccessful().
		AssertOutputContains("superadmin").
		AssertOutputContains("global").
		AssertOutputMissing("team:7")
	if !must(pbac.HasRoleIn(ctx, pbac.Global(), &User{ID: 1}, pbac.Named("superadmin"))) {
		t.Fatal("user 1 holds the global superadmin")
	}

	client.Command("pbac:role:revoke --global 1 superadmin").
		AssertSuccessful().
		AssertErrorOutputContains("No roles assigned.")
	client.AssertDatabaseCount("model_has_roles", 0)
}

func TestAssignARoleOfAContextToAnotherMorphType(t *testing.T) {
	t.Parallel()
	client := newApp(t)
	ctx := client.Context()
	owner := teamRole(t, ctx, 42, "owner")
	role(t, ctx, "owner")

	client.Command("pbac:role:assign --context-type=team --context-id=42 --type=member 7 owner").
		AssertSuccessful().
		AssertOutputContains("team:42")

	client.AssertDatabaseHas("model_has_roles", db.Values{"role_id": must(owner.ID.Value()), "model_type": "member", "model_id": 7})
	client.AssertDatabaseCount("model_has_roles", 1)
}

func TestRevokingARoleOfAContextKeepsTheGlobalOne(t *testing.T) {
	t.Parallel()
	client := newApp(t)
	ctx := client.Context()
	user := &User{ID: 1}
	globalOwner := role(t, ctx, "owner")
	hold(t, ctx, user, globalOwner, teamRole(t, ctx, 3, "owner"))

	client.Command("pbac:role:revoke --context-type=team --context-id=3 1 owner").
		AssertSuccessful().
		AssertOutputContains("global").
		AssertOutputMissing("team:3")

	roles := must(pbac.Roles(ctx, user))
	if len(roles) != 1 || roles[0].ID != globalOwner.ID {
		t.Fatalf("got %v, want only the global owner left", roles)
	}
}

func TestTheCommandsNeedExactlyOnePlace(t *testing.T) {
	t.Parallel()
	client := newApp(t)
	ctx := client.Context()
	role(t, ctx, "superadmin")
	teamRole(t, ctx, 1, "superadmin")

	for _, flags := range []string{
		"",
		"--context-type=team",
		"--context-id=1",
		"--global --context-type=team --context-id=1",
		"--global --context-id=1",
	} {
		for _, command := range []string{"pbac:role:assign", "pbac:role:revoke"} {
			client.Command(command + " " + flags + " 1 superadmin").
				AssertFailed().
				AssertErrorOutputContains("Pass --global or both --context-type and --context-id.")
		}
	}
	client.AssertDatabaseCount("model_has_roles", 0)
}

func TestAMissingRoleFailsCleanly(t *testing.T) {
	t.Parallel()
	client := newApp(t)
	role(t, client.Context(), "owner")

	client.Command("pbac:role:assign --context-type=team --context-id=9 1 owner").
		AssertFailed().
		AssertErrorOutputContains("Role [owner] not found (team:9).")
	client.Command("pbac:role:assign --global 1").AssertExitCode(2)
}

func TestTheDefaultMorphComesFromTheEnvironment(t *testing.T) {
	t.Parallel()
	client := newApp(t, laraveltest.Env(map[string]string{"PBAC_DEFAULT_MORPH": "account"}))
	role(t, client.Context(), "editor")

	client.Command("pbac:role:assign --global 5 editor").AssertSuccessful()
	client.AssertDatabaseHas("model_has_roles", db.Values{"model_type": "account", "model_id": 5})
}

func TestTextKeysAreTakenFromTheCommandLine(t *testing.T) {
	t.Parallel()
	client := newApp(t, withConfig(func(cfg *pbac.Config) { cfg.Keys.ModelMorph = pbac.KeyUUID }))
	ctx := client.Context()
	must(pbac.FindOrCreateRoleIn(ctx, pbac.In(&Member{ID: "0190c3e2-7b3a-7cc0-8f00-00000000000a"}), "editor"))

	client.Command("pbac:role:assign --context-type=team_member --context-id=0190c3e2-7b3a-7cc0-8f00-00000000000a 0190c3e2-7b3a-7cc0-8f00-000000000001 editor").
		AssertSuccessful().
		AssertOutputContains("team_member:0190c3e2-7b3a-7cc0-8f00-00000000000a")
	names := roleNames(must(pbac.Roles(ctx, &pbac.Target{Type: "user", Key: pbac.TextKey("0190c3e2-7b3a-7cc0-8f00-000000000001")})))
	if !slices.Equal(names, []string{"editor"}) {
		t.Fatalf("got %v", names)
	}
}
