package pbac_test

import (
	"context"
	"errors"
	"net/http"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	laravel "go.laravel.com"
	"go.laravel.com/db"
	"go.laravel.com/db/sqlite"
	"go.laravel.com/laraveltest"

	"github.com/kirchDev/laravel-go-pbac"
)

func TestAConditionCannotBeAddedRemovedOrChangedWithoutRevokingTheGrant(t *testing.T) {
	allow := func(context.Context, any, pbac.Permission, []pbac.Target, any) (bool, error) {
		return true, nil
	}
	ctx := newApp(t, withConfig(func(cfg *pbac.Config) {
		cfg.Conditions = map[string]pbac.Condition{"owner": allow, "draft": allow}
	})).Context()
	author := role(t, ctx, "author")
	const permission = "posts.update"

	var unknown *pbac.UnknownConditionError
	if err := author.GivePermissionToWhen(ctx, permission, "unknown"); !errors.As(err, &unknown) || unknown.StatusCode() != http.StatusUnprocessableEntity {
		t.Fatalf("unknown condition returned %v", err)
	}
	if got := must(pbac.FindPermission(ctx, permission)); got != nil {
		t.Fatalf("an unknown condition created permission %v", got)
	}

	check(t, author.GivePermissionToWhen(ctx, permission, "owner"))
	check(t, author.GivePermissionToWhen(ctx, permission, "owner"))
	var conflict *pbac.GrantConditionConflictError
	if err := author.GivePermissionToWhen(ctx, permission, "draft"); !errors.As(err, &conflict) || conflict.StatusCode() != http.StatusConflict {
		t.Fatalf("changing a condition returned %v", err)
	}
	if err := author.GivePermissionTo(ctx, permission); !errors.As(err, &conflict) {
		t.Fatalf("removing a condition returned %v", err)
	}
	check(t, author.GivePermissionToWhen(ctx, permission, "owner"))
	if !must(author.HasPermissionTo(ctx, permission)) {
		t.Fatal("the conditional grant is missing")
	}

	check(t, author.RevokePermissionTo(ctx, permission))
	if must(author.HasPermissionTo(ctx, permission)) {
		t.Fatal("the conditional grant survived revocation")
	}
	check(t, author.GivePermissionTo(ctx, permission))
	if err := author.GivePermissionToWhen(ctx, permission, "draft"); !errors.As(err, &conflict) {
		t.Fatalf("adding a condition returned %v", err)
	}
}

func TestAConditionalGrantUsesTheOriginalModelsAndRechecksWithinTheRequest(t *testing.T) {
	actor := &User{ID: 1, Name: "author"}
	record := &Project{ID: 5, Teams: []int64{7}}
	const permission = "projects.update"
	condition := func(ctx context.Context, givenActor any, givenPermission pbac.Permission, contexts []pbac.Target, givenRecord any) (bool, error) {
		if givenActor != actor || givenRecord != record || givenPermission.Name != permission || givenPermission.ID.IsZero() {
			t.Fatalf("condition received actor %v, record %v and permission %v", givenActor, givenRecord, givenPermission)
		}
		if len(contexts) != 2 || contexts[0].String() != "team:7" || contexts[1].String() != "team:8" || len(pbac.Contexts(ctx)) != 2 {
			t.Fatalf("condition received contexts %v", contexts)
		}

		return actor.Name == "author" && len(record.Teams) == 1, nil
	}
	ctx := newApp(t, withConfig(func(cfg *pbac.Config) {
		cfg.Conditions = map[string]pbac.Condition{"owner": condition}
	})).Context()
	author := teamRole(t, ctx, 7, "author")
	check(t, author.GivePermissionToWhen(ctx, permission, "owner"))
	hold(t, ctx, actor, author)

	ctx = within(t, ctx, &Team{ID: 7}, &Team{ID: 8})
	target := pbac.TargetOf(record)
	bare := (pbac.Target{Type: target.Type, Key: target.Key}).Within(&Team{ID: 7})
	if allows(t, ctx, actor, permission) || allows(t, ctx, actor, permission, bare) {
		t.Fatal("a grant with a condition matched without a record")
	}

	decision := must(pbac.Inspect(ctx, actor, permission, target))
	if !decision.Allowed() {
		t.Fatal("the condition should match the original models")
	}
	if !strings.Contains(decision.Trace().Formatted(), "condition=owner") {
		t.Fatalf("the trace did not name the condition: %s", decision.Trace().Formatted())
	}
	if allows(t, ctx, actor, permission, bare) {
		t.Fatal("a target named by type and key reused an allowed decision")
	}
	record.Teams = append(record.Teams, 8)
	if decision := must(pbac.Inspect(ctx, actor, permission, target)); decision.Reason() != pbac.ReasonNoMatchingRolePermission {
		t.Fatalf("a changed record should be denied, got %s", decision.Reason())
	}
	record.Teams = record.Teams[:1]
	if !allows(t, ctx, actor, permission, target) {
		t.Fatal("a previous denial survived a change to the record")
	}
}

func TestAFailingConditionLeavesOtherGrantsApplicable(t *testing.T) {
	const permission = "posts.update"
	for name, condition := range map[string]pbac.Condition{
		"error": func(context.Context, any, pbac.Permission, []pbac.Target, any) (bool, error) {
			return true, errors.New("owner data unavailable")
		},
		"panic": func(context.Context, any, pbac.Permission, []pbac.Target, any) (bool, error) {
			panic("owner data unavailable")
		},
		"unregistered": func(context.Context, any, pbac.Permission, []pbac.Target, any) (bool, error) {
			t.Error("an unregistered condition used another callback")

			return true, nil
		},
	} {
		t.Run(name, func(t *testing.T) {
			ctx := newApp(t, withConfig(func(cfg *pbac.Config) {
				cfg.Conditions = map[string]pbac.Condition{"owner": condition}
			})).Context()
			actor := &User{ID: 1}
			record := pbac.TargetOf(&Post{ID: 2})
			author := role(t, ctx, "author")
			check(t, author.GivePermissionToWhen(ctx, permission, "owner", record))
			if name == "unregistered" {
				// The stored grant can come from an application with a different registry.
				_, err := db.Table("role_has_permissions").WhereEq("role_id", author.ID.String()).
					Update(ctx, db.Values{"condition": "missing"})
				check(t, err)
			}
			hold(t, ctx, actor, author)
			if decision := must(pbac.Inspect(ctx, actor, permission, record)); decision.Reason() != pbac.ReasonNoMatchingRolePermission {
				t.Fatalf("the condition should fail closed, got %s", decision.Reason())
			}

			editor := role(t, ctx, "editor", permission)
			hold(t, ctx, actor, editor)
			if err := pbac.Ability[User](ctx, permission, record)(actor); err != nil {
				t.Fatalf("the fallback role should allow, got %v", err)
			}
		})
	}
}

func TestCompetingGrantsKeepTheFirstCondition(t *testing.T) {
	allow := func(context.Context, any, pbac.Permission, []pbac.Target, any) (bool, error) {
		return true, nil
	}
	client := laraveltest.New(t, laravel.Options{
		Drivers: []db.Driver{sqlite.Driver},
		Packages: []laravel.Package{pbac.New(func(cfg *pbac.Config) {
			cfg.Conditions = map[string]pbac.Condition{"owner": allow, "draft": allow}
		})},
	}, laraveltest.Env(map[string]string{"DATABASE_URL": "sqlite://" + filepath.Join(t.TempDir(), "pbac.sqlite")}))
	client.Command("migrate").AssertSuccessful()
	ctx := client.Context()
	author := role(t, ctx, "author")

	type result struct {
		condition string
		err       error
	}
	start := make(chan struct{})
	results := make(chan result, 2)
	for _, name := range []string{"owner", "draft"} {
		go func() {
			<-start
			results <- result{name, author.GivePermissionToWhen(client.Context(), "posts.update", name)}
		}()
	}
	close(start)
	winner, loser := <-results, <-results
	if winner.err != nil {
		winner, loser = loser, winner
	}
	check(t, winner.err)
	var conflict *pbac.GrantConditionConflictError
	if !errors.As(loser.err, &conflict) {
		t.Fatalf("the second grant should conflict, got %v", loser.err)
	}
	check(t, author.GivePermissionToWhen(ctx, "posts.update", winner.condition))
}

func TestPermissionNamesRequireAnUnconditionalGrantForEveryModel(t *testing.T) {
	ctx := newApp(t, withConfig(func(cfg *pbac.Config) {
		cfg.Conditions = map[string]pbac.Condition{"owner": func(context.Context, any, pbac.Permission, []pbac.Target, any) (bool, error) {
			return true, nil
		}}
	})).Context()
	actor := &User{ID: 1}
	author := role(t, ctx, "author")
	editor := role(t, ctx, "editor", "posts.update")
	hold(t, ctx, actor, author, editor)
	check(t, author.GivePermissionToWhen(ctx, "posts.update", "owner"))
	check(t, author.GivePermissionToWhen(ctx, "posts.delete", "owner"))
	check(t, author.GivePermissionTo(ctx, "posts.view", pbac.TargetOf(&Post{ID: 2})))

	if names := must(pbac.PermissionNames(ctx, actor)); !slices.Equal(names, []string{"posts.update"}) {
		t.Fatalf("PermissionNames returned %v", names)
	}
}
