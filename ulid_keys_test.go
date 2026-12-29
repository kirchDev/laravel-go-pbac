package pbac_test

import (
	"context"
	"strings"
	"testing"

	laravel "go.laravel.com"
	"go.laravel.com/db"
	"go.laravel.com/laraveltest"
	"go.laravel.com/model"
	"go.laravel.com/schema"

	"github.com/kirchDev/laravel-go-pbac"
)

// Pilot, Crew and Flight have ULID keys, which Laravel for Go wrote in upper
// case before v0.4.0 and writes in lower case since.
type Pilot struct {
	ID   string `db:",ulid"`
	Name string
}

type Crew struct {
	ID   string `db:",ulid"`
	Name string
}

type Flight struct {
	ID     string `db:",ulid"`
	CrewID string
}

func (f Flight) PBACContexts() []any { return []any{&Crew{ID: f.CrewID}} }

const (
	storedPilot      = "01ARZ3NDEKTSV4RRFFQ69G5FAV"
	storedCrew       = "01ARZ3NDEKTSV4RRFFQ69G5FAW"
	storedFlight     = "01ARZ3NDEKTSV4RRFFQ69G5FAX"
	storedRole       = "01ARZ3NDEKTSV4RRFFQ69G5FAY"
	storedPermission = "01ARZ3NDEKTSV4RRFFQ69G5FAZ"
	storedPolicy     = "01ARZ3NDEKTSV4RRFFQ69G5FB0"
)

// storedULIDs returns an application whose own rows and PBAC rows all have
// the uppercase keys an earlier release wrote: the pilot may board one flight
// through a role of the crew, and a policy denies landing in that crew.
func storedULIDs(t *testing.T) *laraveltest.Client {
	t.Helper()
	client := newApp(t, withConfig(func(cfg *pbac.Config) {
		cfg.Keys.Primary, cfg.Keys.ModelMorph, cfg.Keys.TargetMorph = pbac.KeyULID, pbac.KeyULID, pbac.KeyULID
		cfg.Policies = map[string]pbac.AccessPolicy{
			"grounded": func(context.Context, any, string, []pbac.Target, any) (pbac.PolicyResult, error) {
				return pbac.PolicyDeny, nil
			},
		}
	}), laraveltest.OptionFunc(func(_ testing.TB, options *laravel.Options) {
		options.Migrations = append(options.Migrations, db.Migration{
			Name: "2026_01_01_000001_create_flights",
			Run: func(ctx context.Context) error {
				for _, name := range []string{"pilots", "crews"} {
					if err := schema.Create(ctx, name, func(table *schema.Blueprint) {
						table.ULID("id").Primary()
						table.String("name")
					}); err != nil {
						return err
					}
				}

				return schema.Create(ctx, "flights", func(table *schema.Blueprint) {
					table.ULID("id").Primary()
					table.ULID("crew_id")
				})
			},
		})
	}))
	ctx := client.Context()
	insert := func(table string, values db.Values) {
		t.Helper()
		check(t, db.Table(table).Insert(ctx, values))
	}
	insert("pilots", db.Values{"id": storedPilot, "name": "Ada"})
	insert("crews", db.Values{"id": storedCrew, "name": "Night"})
	insert("flights", db.Values{"id": storedFlight, "crew_id": storedCrew})
	insert("roles", db.Values{"id": storedRole, "name": "captain", "context_type": "crew", "context_id": storedCrew})
	insert("permissions", db.Values{"id": storedPermission, "name": "flights.board"})
	insert("role_has_permissions", db.Values{
		"role_id": storedRole, "permission_id": storedPermission, "target_type": "flight", "target_id": storedFlight,
	})
	insert("model_has_roles", db.Values{"role_id": storedRole, "model_type": "pilot", "model_id": storedPilot})
	landing := must(pbac.FindOrCreatePermission(ctx, "flights.land"))
	insert("policies", db.Values{
		"id": storedPolicy, "name": "grounded", "applies_to": "users", "all_permissions": false, "enabled": true,
		"context_type": "crew", "context_id": storedCrew,
	})
	insert("policy_has_permissions", db.Values{"policy_id": storedPolicy, "permission_id": landing.ID.String()})

	return client
}

// flying reports what the only stored pilot may do with the only stored
// flight, both read back as the application reads them.
func flying(t *testing.T, client *laraveltest.Client, ability string) bool {
	t.Helper()
	ctx := client.Context()
	pilot := must(model.Query[Pilot]().Where("name", "=", "Ada").First(ctx))
	crew := must(model.Query[Crew]().Where("name", "=", "Night").First(ctx))
	flight := must(model.Query[Flight]().First(ctx))

	return must(pbac.Allows(within(t, ctx, &crew), &pilot, ability, pbac.TargetOf(&flight)))
}

func TestStoredUppercaseULIDsKeepWorkingBesideNewOnes(t *testing.T) {
	t.Parallel()
	client := storedULIDs(t)
	ctx := client.Context()

	if !flying(t, client, "flights.board") {
		t.Fatal("the stored holder, role, context and target keys should still match")
	}

	// A pilot, a role and a grant created now get lowercase keys and share
	// the stored crew.
	crew := &Crew{ID: storedCrew}
	grace := Pilot{Name: "Grace"}
	check(t, model.Create(ctx, &grace))
	mate := must(pbac.FindOrCreateRoleIn(ctx, pbac.In(crew), "mate"))
	if grace.ID != strings.ToLower(grace.ID) || mate.ID.String() != strings.ToLower(mate.ID.String()) {
		t.Fatalf("expected new lowercase keys, got %s and %s", grace.ID, mate.ID)
	}
	check(t, mate.GivePermissionTo(ctx, "flights.land"))
	check(t, pbac.AssignRoleIn(ctx, pbac.In(crew), &grace, mate))
	ada := &Pilot{ID: storedPilot}
	check(t, pbac.AssignRoleIn(ctx, pbac.In(crew), ada, mate))

	// The policy stored for the uppercase crew denies old and new pilots, and
	// its uppercase key still reaches it.
	flight := pbac.Target{Type: "flight", Key: pbac.TextKey(storedFlight)}
	in := within(t, ctx, crew)
	policyDenies := func(want bool) {
		t.Helper()
		for _, pilot := range []*Pilot{ada, &grace} {
			decision := must(pbac.Inspect(in, pilot, "flights.land", flight))
			if denied := decision.Reason() == pbac.ReasonPolicyDenied; denied != want || decision.Allowed() == want {
				t.Fatalf("pilot %s: policy denial should be %t, got %v", pilot.ID, want, decision.Reason())
			}
		}
	}
	policyDenies(true)
	client.Command("pbac:policy --disable=" + storedPolicy).AssertSuccessful()
	pbac.ForgetCached(ctx)
	policyDenies(false)
	client.Command("pbac:policy --enable=" + storedPolicy).AssertSuccessful()
	pbac.ForgetCached(ctx)
	policyDenies(true)

	check(t, pbac.RemoveRoleIn(ctx, pbac.In(crew), ada, pbac.RoleKey(storedRole)))
	if flying(t, client, "flights.board") {
		t.Fatal("removing the stored role should end its access")
	}
	check(t, pbac.CleanupModel(ctx, crew))
	client.AssertDatabaseCount("roles", 0).AssertDatabaseCount("policies", 0).AssertDatabaseCount("model_has_roles", 0)
}

// The statements are the ones "Upgrade from 0.4" gives.
func TestLowercasedApplicationULIDsNeedTheirPBACCopiesLowercased(t *testing.T) {
	t.Parallel()
	client := storedULIDs(t)
	ctx := client.Context()
	// Every pilot may land unless the crew's policy denies it.
	free := must(pbac.FindOrCreateRole(ctx, "free"))
	check(t, free.GivePermissionTo(ctx, "flights.land"))
	check(t, pbac.AssignRoleIn(ctx, pbac.Global(), &Pilot{ID: storedPilot}, free))
	if !flying(t, client, "flights.board") || flying(t, client, "flights.land") {
		t.Fatal("before the change the role should allow and the policy should deny")
	}

	run := func(statements ...string) {
		t.Helper()
		for _, statement := range statements {
			must(db.Exec(ctx, statement))
		}
		pbac.ForgetCached(ctx)
	}
	run(
		"UPDATE pilots SET id = lower(id)",
		"UPDATE crews SET id = lower(id)",
		"UPDATE flights SET id = lower(id), crew_id = lower(crew_id)",
	)
	if flying(t, client, "flights.board") {
		t.Fatal("PBAC compares keys exactly, so the old copies should no longer match")
	}
	run("UPDATE model_has_roles SET model_id = lower(model_id) WHERE model_type = 'pilot'")
	if !flying(t, client, "flights.land") {
		t.Fatal("a policy stored for the uppercase crew should no longer apply")
	}

	run(
		"UPDATE roles SET context_id = lower(context_id) WHERE context_type = 'crew'",
		"UPDATE policies SET context_id = lower(context_id) WHERE context_type = 'crew'",
		"UPDATE role_has_permissions SET target_id = lower(target_id) WHERE target_type = 'flight'",
	)
	if !flying(t, client, "flights.board") || flying(t, client, "flights.land") {
		t.Fatal("lowercasing the copies should restore the role and the denial")
	}
}
