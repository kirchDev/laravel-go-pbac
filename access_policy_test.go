package pbac_test

import (
	"context"
	"errors"
	"testing"

	laravel "go.laravel.com"
	"go.laravel.com/auth"
	"go.laravel.com/config"
	"go.laravel.com/db"
	"go.laravel.com/db/sqlite"
	"go.laravel.com/laraveltest"

	"github.com/kirchDev/laravel-go-pbac"
)

func TestStoredAccessPolicyDeniesWithoutRegisteredCode(t *testing.T) {
	t.Parallel()
	ctx := newApp(t).Context()
	user := &User{ID: 1}
	hold(t, ctx, user, role(t, ctx, "editor", "posts.update"))
	if !allows(t, ctx, user, "posts.update") {
		t.Fatal("the global role should allow updating")
	}

	// Simulate a policy installed by another application sharing the database.
	id := must(db.Table("policies").InsertGetID(ctx, db.Values{
		"name": "archived", "applies_to": "users", "all_permissions": true,
	}))
	pbac.ForgetCached(ctx)
	decision := must(pbac.Inspect(ctx, user, "posts.update"))
	if decision == nil || !decision.Denied() || decision.Reason() != "pbac.policy_denied" {
		t.Fatalf("got %v, want the stored policy to deny despite the global role", decision)
	}
	trace := decision.Trace().All()
	if len(trace) != 1 || trace[0].Step != "policy_denied" || trace[0].Context[0].Value != id ||
		pbac.LastDecision(ctx) != decision {
		t.Fatalf("got trace %v, want the denial attributed to the stored policy", trace)
	}
}

func TestAccessPolicyDenialOverridesAConditionalRoleGrant(t *testing.T) {
	t.Parallel()
	const ability = "posts.update"
	user := &User{ID: 1}
	actor := &pbac.Target{Type: "user", Key: pbac.IntKey(1)}
	post := &Post{ID: 2}
	owner := true
	archived := false
	ctx := newApp(t, withConfig(func(cfg *pbac.Config) {
		cfg.Conditions = map[string]pbac.Condition{
			"owner": func(_ context.Context, givenActor any, _ pbac.Permission, _ []pbac.Target, record any) (bool, error) {
				return owner && givenActor == actor && record == post, nil
			},
		}
		cfg.Policies = map[string]pbac.AccessPolicy{
			"archived": func(context.Context, any, string, []pbac.Target, any) (pbac.PolicyResult, error) {
				if archived {
					return pbac.PolicyDeny, nil
				}

				return pbac.PolicyAbstain, nil
			},
		}
	})).Context()
	editor := role(t, ctx, "editor")
	check(t, editor.GivePermissionToWhen(ctx, ability, "owner"))
	hold(t, ctx, user, editor)
	must(pbac.CreatePolicyEntry(ctx, pbac.PolicySettings{
		Name: "archived", Audience: pbac.PolicyUsers, Permissions: []string{ability},
	}))
	target := pbac.TargetOf(post)

	if got := must(pbac.Inspect(ctx, actor, ability, target)).Reason(); got != pbac.ReasonRolePermissionAllowed {
		t.Fatalf("with the policy abstaining, got %s, want a conditional role grant", got)
	}
	archived = true
	if got := must(pbac.Inspect(ctx, actor, ability, target)).Reason(); got != pbac.ReasonPolicyDenied {
		t.Fatalf("with the post archived, got %s, want a policy denial", got)
	}
	archived = false
	owner = false
	if got := must(pbac.Inspect(ctx, actor, ability, target)).Reason(); got != pbac.ReasonNoMatchingRolePermission {
		t.Fatalf("with the policy abstaining and the condition now false, got %s, want no matching role grant", got)
	}
}

func TestGuestAbilityUsesTheOriginalRecordAndReevaluatesThePolicy(t *testing.T) {
	t.Parallel()
	post := &Post{ID: 1}
	team := &Team{ID: 7}
	public := true
	ctx := newApp(t, withConfig(func(cfg *pbac.Config) {
		cfg.Policies = map[string]pbac.AccessPolicy{
			"public": func(ctx context.Context, actor any, ability string, contexts []pbac.Target, record any) (pbac.PolicyResult, error) {
				if actor != nil || record != post || ability != "posts.view" ||
					len(contexts) != 1 || contexts[0].String() != "team:7" ||
					len(pbac.Contexts(ctx)) != 1 {
					t.Errorf("unexpected policy arguments: %v, %q, %v, %v", actor, ability, contexts, record)

					return pbac.PolicyDeny, nil
				}
				if public {
					return pbac.PolicyAllow, nil
				}

				return pbac.PolicyAbstain, nil
			},
		}
	})).Context()
	must(pbac.FindOrCreatePermission(ctx, "posts.view"))
	check(t, db.Table("policies").Insert(ctx, db.Values{
		"name": "public", "applies_to": "guests", "all_permissions": true,
	}))
	pbac.ForgetCached(ctx)

	in := within(t, ctx, team)
	guestAbility := pbac.GuestAbility[User]("posts.view", pbac.TargetOf(post))
	if err := auth.AuthorizeFor(in, nil, guestAbility); err != nil {
		t.Fatalf("the policy should allow the guest: %v", err)
	}
	if err := auth.AuthorizeFor(in, nil, pbac.Ability[User]("posts.view", pbac.TargetOf(post))); err == nil {
		t.Fatal("the regular Laravel ability should deny the guest")
	}

	public = false
	if err := auth.AuthorizeFor(in, nil, guestAbility); denialMessage(err) != pbac.ReasonNoMatchingRolePermission {
		t.Fatalf("got %v, want the same check denied after the policy abstains", err)
	}
	public = true
	if err := auth.AuthorizeFor(in, nil, guestAbility); err != nil {
		t.Fatalf("the policy should override the remembered role denial: %v", err)
	}
}

func TestPolicyEntryReplacementKeepsTheSwitchAndChangesAllLinks(t *testing.T) {
	t.Parallel()
	ctx := newApp(t, withConfig(func(cfg *pbac.Config) {
		cfg.Keys.Primary = pbac.KeyUUID
		cfg.Tables.Policies = "access_rules"
		cfg.Tables.PolicyHasPermissions = "access_rule_permissions"
		cfg.Columns.PermissionPivotKey = "policy_id"
		cfg.Policies = map[string]pbac.AccessPolicy{
			"public": func(context.Context, any, string, []pbac.Target, any) (pbac.PolicyResult, error) {
				return pbac.PolicyAllow, nil
			},
		}
	})).Context()
	user := &User{ID: 1}
	for _, ability := range []string{"posts.view", "posts.share"} {
		must(pbac.FindOrCreatePermission(ctx, ability))
	}

	settings := pbac.PolicySettings{
		Name: "public", Audience: pbac.PolicyAll, Permissions: []string{"posts.view", "posts.view"},
	}
	id := must(pbac.CreatePolicyEntry(ctx, settings))
	if !allows(t, ctx, user, "posts.view") || allows(t, ctx, user, "posts.share") {
		t.Fatal("only the linked permission should be allowed")
	}

	settings.Permissions = []string{"posts.share", "missing"}
	var missing *pbac.PermissionNotFoundError
	if err := pbac.ReplacePolicyEntry(ctx, id, settings); !errors.As(err, &missing) {
		t.Fatalf("got %v, want the missing permission error", err)
	}
	if !allows(t, ctx, user, "posts.view") || allows(t, ctx, user, "posts.share") {
		t.Fatal("the failed replacement must keep the original permission links")
	}

	check(t, pbac.SetPolicyEntryEnabled(ctx, id, false))
	settings.Permissions = []string{"posts.share"}
	check(t, pbac.ReplacePolicyEntry(ctx, id, settings))
	if allows(t, ctx, user, "posts.share") {
		t.Fatal("replacing an entry must preserve its disabled switch")
	}
	check(t, pbac.SetPolicyEntryEnabled(ctx, id, true))
	if allows(t, ctx, user, "posts.view") || !allows(t, ctx, user, "posts.share") {
		t.Fatal("only the new permission should be allowed after enabling")
	}
	check(t, pbac.DeletePolicyEntry(ctx, id))
	if allows(t, ctx, user, "posts.share") {
		t.Fatal("deleting the entry must remove its allowance")
	}
}

func TestPolicyCommandManagesAnEntryWithoutItsCode(t *testing.T) {
	t.Parallel()
	client := newApp(t)
	ctx := client.Context()
	must(db.Table("policies").InsertGetID(ctx, db.Values{
		"id": 1, "name": "archived", "applies_to": "all", "all_permissions": true,
		"context_type": "team", "context_id": "7", "enabled": false,
	}))

	client.Command("pbac:policy").AssertSuccessful().
		AssertOutputContains("Audience").AssertOutputContains("archived").
		AssertOutputContains("team:7").AssertOutputContains("No")
	client.Command("pbac:policy --enable=1").AssertSuccessful()
	client.Command("pbac:policy --enable=1 --disable=1").AssertFailed()
	client.Command("pbac:policy").AssertSuccessful().AssertOutputContains("Yes")
	client.Command("pbac:policy --disable=1").AssertSuccessful()
	client.Command("pbac:policy --disable=0").AssertFailed()
	client.Command("pbac:policy --disable=42").AssertFailed().AssertErrorOutputContains("Unknown policy entry [42].")
	client.Command("pbac:policy --delete=1").AssertFailed().AssertErrorOutputContains("Deletion requires confirmation")
	client.Command("pbac:policy --delete=1", laraveltest.Answer("Delete policy entry [1]?", "no")).AssertFailed()
	client.Command("pbac:policy").AssertSuccessful().AssertOutputContains("archived").AssertOutputContains("No")
	client.Command("pbac:policy --delete=1 --force").AssertSuccessful()
	client.Command("pbac:policy").AssertSuccessful().AssertOutputMissing("archived")
}

func TestContextPolicyDenialsHaveWiderScopeThanAllowances(t *testing.T) {
	t.Parallel()
	answer := pbac.PolicyAllow
	ctx := newApp(t, withConfig(func(cfg *pbac.Config) {
		cfg.Policies = map[string]pbac.AccessPolicy{
			"scope": func(context.Context, any, string, []pbac.Target, any) (pbac.PolicyResult, error) {
				return answer, nil
			},
		}
	})).Context()
	const ability = "projects.view"
	must(pbac.FindOrCreatePermission(ctx, ability))
	team := &Team{ID: 7}
	user := &User{ID: 1}
	must(pbac.CreatePolicyEntry(ctx, pbac.PolicySettings{
		Name: "scope", Audience: pbac.PolicyAll, Permissions: []string{ability}, Context: team,
	}))
	in := within(t, ctx, team)
	otherTeam := pbac.TargetOf(&Team{ID: 8})
	project := pbac.TargetOf(&Project{ID: 1, Teams: []int64{7}})
	unrelated := pbac.TargetOf(&Project{ID: 2, Teams: []int64{8}})

	for _, test := range []struct {
		name   string
		ctx    context.Context
		record pbac.Target
		allow  bool
		deny   bool
	}{
		{"inactive but named", ctx, project, false, true},
		{"inactive but is the context", ctx, pbac.TargetOf(team), false, true},
		{"active and named", in, project, true, true},
		{"active and named by the same type", in, otherTeam.Within(team), true, true},
		{"active with a bare record of the same type", in, otherTeam, false, true},
		{"active but excluded by the record", in, unrelated, false, true},
		{"neither active nor named", ctx, unrelated, false, false},
	} {
		t.Run(test.name, func(t *testing.T) {
			answer = pbac.PolicyAllow
			got := must(pbac.Inspect(test.ctx, user, ability, test.record))
			if got.Allowed() != test.allow {
				t.Fatalf("got %s, want allowed = %v", got.Reason(), test.allow)
			}
			answer = pbac.PolicyDeny
			got = must(pbac.Inspect(test.ctx, user, ability, test.record))
			if denied := got.Reason() == pbac.ReasonPolicyDenied; denied != test.deny {
				t.Fatalf("got %s, want policy denial = %v", got.Reason(), test.deny)
			}
		})
	}
}

func TestPoliciesFailClosedAndADenialForAnUnmanagedAbilitySkipsFallback(t *testing.T) {
	t.Parallel()
	user := &pbac.Target{Type: "user", Key: pbac.IntKey(1)}
	mode := pbac.PolicyAllow
	var fail error
	panics := false
	ctx := newApp(t, withConfig(func(cfg *pbac.Config) {
		cfg.Policies = map[string]pbac.AccessPolicy{
			"guard": func(_ context.Context, actor any, _ string, _ []pbac.Target, record any) (pbac.PolicyResult, error) {
				if actor != user || record != nil {
					t.Errorf("got actor %v and record %v, want the original target actor and no record", actor, record)
				}
				if panics {
					panic("policy failed")
				}

				return mode, fail
			},
		}
	})).Context()
	must(pbac.CreatePolicyEntry(ctx, pbac.PolicySettings{Name: "guard", Audience: pbac.PolicyAll, AllPermissions: true}))
	ability := pbac.AbilityOr("posts.unknown", func(context.Context, *pbac.Target) error { return nil })
	if err := auth.AuthorizeFor(ctx, user, ability); err != nil {
		t.Fatalf("an allowance for an unmanaged ability should leave it to the fallback: %v", err)
	}

	mode = pbac.PolicyDeny
	if err := auth.AuthorizeFor(ctx, user, ability); denialMessage(err) != pbac.ReasonPolicyDenied {
		t.Fatalf("got %v, want the policy denial for an unmanaged ability", err)
	}
	mode, fail = pbac.PolicyAllow, errors.New("policy failed")
	if err := auth.AuthorizeFor(ctx, user, ability); denialMessage(err) != pbac.ReasonPolicyDenied {
		t.Fatalf("got %v, want the policy error to deny", err)
	}
	fail, panics = nil, true
	if err := auth.AuthorizeFor(ctx, user, ability); denialMessage(err) != pbac.ReasonPolicyDenied {
		t.Fatalf("got %v, want the policy panic to deny", err)
	}
}

func TestPolicyListIsCachedOutsideTransactionsAndRetriesAFailedLoad(t *testing.T) {
	t.Parallel()
	client := laraveltest.New(t, laravel.Options{
		Drivers: []db.Driver{sqlite.Driver}, Packages: []laravel.Package{pbac.New()},
		Configure: func(cfg *config.Config, _ *config.Env) {
			cfg.Database.Connections = map[string]config.Connection{"secondary": {URL: "sqlite::memory:"}}
		},
	}, laraveltest.Env(map[string]string{"DATABASE_URL": "sqlite::memory:"}))
	ctx := client.Context()
	const ability = "posts.update"
	user := &User{ID: 1}

	result := must(pbac.Inspect(ctx, user, ability))
	if result.Reason() != pbac.ReasonPolicyDenied || result.Trace().All()[0].Step != "policy_load_failed" {
		t.Fatalf("got %v, want a load failure to deny", result)
	}
	client.Command("migrate --force").AssertSuccessful()
	if decision := must(pbac.Inspect(ctx, user, ability)); decision != nil {
		t.Fatal("the failed policy read must not be cached")
	}
	hold(t, ctx, user, role(t, ctx, "editor", ability))
	if !allows(t, ctx, user, ability) {
		t.Fatal("the role should allow updating")
	}

	rollback := errors.New("roll back the seeded policy")
	err := db.Transaction(ctx, func(ctx context.Context) error {
		check(t, db.Table("policies").Insert(ctx, db.Values{
			"name": "archived", "applies_to": "all", "all_permissions": true,
		}))
		if allows(t, ctx, user, ability) {
			t.Fatal("the transaction must see its policy despite the cached empty list")
		}

		return rollback
	})
	if !errors.Is(err, rollback) {
		t.Fatalf("transaction returned %v, want the rollback sentinel", err)
	}
	if !allows(t, ctx, user, ability) {
		t.Fatal("the rolled-back policy must not affect the outside check")
	}

	check(t, db.Table("policies").Insert(ctx, db.Values{
		"name": "archived", "applies_to": "all", "all_permissions": true,
	}))
	if !allows(t, ctx, user, ability) {
		t.Fatal("a direct database write must be invisible until invalidation")
	}
	pbac.ForgetCached(ctx)
	if allows(t, ctx, user, ability) {
		t.Fatal("the stored denial must take precedence after invalidation")
	}

	client.Command("migrate --force --database=secondary").AssertSuccessful()
	secondary := db.Connection(ctx, "secondary")
	if decision := must(pbac.Inspect(secondary, user, ability)); decision != nil {
		t.Fatal("the policy and permission caches must not cross connections")
	}
}
