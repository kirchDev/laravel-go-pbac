package pbac_test

import (
	"context"
	"errors"
	"testing"

	laravel "go.laravel.com"
	"go.laravel.com/auth"
	"go.laravel.com/config"
	"go.laravel.com/laraveltest"
	"go.laravel.com/routing"
	"go.laravel.com/web"

	"github.com/kirchDev/laravel-go-pbac"
)

// UpdatePost is a policy that PBAC decides once posts.update exists, and the
// ownership rule decides until then.
func UpdatePost(ctx context.Context, post *Post, ownerID int64) auth.Ability[User] {
	return pbac.AbilityOr(ctx, "posts.update", func(user *User) error {
		return auth.Allow(user.ID == ownerID)
	}, pbac.TargetOf(post))
}

// PublishPost is a policy that only PBAC decides.
func PublishPost(ctx context.Context, post *Post) auth.Ability[User] {
	return pbac.Ability[User](ctx, "posts.publish", pbac.TargetOf(post))
}

func denialMessage(err error) string {
	var denial *auth.Denial
	if !errors.As(err, &denial) {
		return ""
	}

	return denial.Message
}

func TestAbilityOrFallsBackUntilPBACManagesTheAbility(t *testing.T) {
	t.Parallel()
	ctx := newApp(t).Context()
	owner, other := &User{ID: 1}, &User{ID: 2}
	post := &Post{ID: 10}

	if err := auth.AuthorizeFor(owner, UpdatePost(ctx, post, owner.ID)); err != nil {
		t.Fatalf("got %v, want the owner allowed by the fallback", err)
	}
	if err := auth.AuthorizeFor(other, UpdatePost(ctx, post, owner.ID)); err == nil {
		t.Fatal("the fallback denies another user")
	}

	// Once the permission exists, PBAC decides, and ownership alone no longer
	// counts.
	editor := role(t, ctx, "editor", "posts.update")
	check(t, pbac.AssignRoleIn(ctx, pbac.Global(), other, editor))
	if err := auth.AuthorizeFor(other, UpdatePost(ctx, post, owner.ID)); err != nil {
		t.Fatalf("got %v, want the editor allowed by PBAC", err)
	}
	err := auth.AuthorizeFor(owner, UpdatePost(ctx, post, owner.ID))
	if denialMessage(err) != pbac.ReasonNoMatchingRolePermission {
		t.Fatalf("got %v, want PBAC's denial for the owner without a role", err)
	}
}

func TestAbilityDeniesWhatPBACDoesNotManage(t *testing.T) {
	t.Parallel()
	ctx := newApp(t).Context()
	user := &User{ID: 1}
	post := &Post{ID: 1}

	err := auth.AuthorizeFor(user, PublishPost(ctx, post))
	if denialMessage(err) != pbac.ReasonPermissionNotFound {
		t.Fatalf("got %v, want %s", err, pbac.ReasonPermissionNotFound)
	}

	publisher := must(pbac.FindOrCreateRole(ctx, "publisher"))
	check(t, publisher.GivePermissionTo(ctx, "posts.publish", pbac.TargetOf(post)))
	check(t, pbac.AssignRoleIn(ctx, pbac.Global(), user, publisher))
	if ok := must(auth.Allows(user, PublishPost(ctx, post))); !ok {
		t.Fatal("the targeted grant allows publishing this post")
	}
	if ok := must(auth.Allows(user, PublishPost(ctx, &Post{ID: 2}))); ok {
		t.Fatal("the targeted grant doesn't cover another post")
	}
	if got := pbac.LastDecision(ctx); got == nil || got.Denied() != true {
		t.Fatalf("got %v, want the last decision to be the denial", got)
	}
}

func TestTheFallbackCanBeTurnedOff(t *testing.T) {
	t.Parallel()
	ctx := newApp(t, withConfig(func(cfg *pbac.Config) { cfg.FallbackToPolicies = false })).Context()
	owner := &User{ID: 1}
	post := &Post{ID: 1}

	err := auth.AuthorizeFor(owner, UpdatePost(ctx, post, owner.ID))
	if denialMessage(err) != pbac.ReasonPermissionNotFound {
		t.Fatalf("got %v, want the unmanaged ability denied", err)
	}

	check(t, pbac.AssignRoleIn(ctx, pbac.Global(), owner, role(t, ctx, "editor", "posts.update")))
	if err := auth.AuthorizeFor(owner, UpdatePost(ctx, post, owner.ID)); err != nil {
		t.Fatalf("got %v, want PBAC-managed abilities still granted", err)
	}
}

func TestADenialReachesTheBrowserAsA403(t *testing.T) {
	t.Parallel()
	client := newApp(t, laraveltest.OptionFunc(func(_ testing.TB, options *laravel.Options) {
		options.Routes.Web = func(route *routing.Router, _ *config.Config) {
			route.Get("/posts/{post}/publish", func(r *web.Request) *web.Response {
				user := &User{ID: 1}
				if err := auth.AuthorizeFor(user, PublishPost(r, &Post{ID: 1})); err != nil {
					return web.Fail(err)
				}

				return web.Text("published")
			})
		}
	}))
	ctx := client.Context()
	must(pbac.FindOrCreatePermission(ctx, "posts.publish"))

	client.Get("/posts/1/publish").AssertForbidden()

	check(t, pbac.AssignRoleIn(ctx, pbac.Global(), &User{ID: 1}, role(t, ctx, "publisher", "posts.publish")))
	client.Get("/posts/1/publish").AssertOK().AssertSee("published")
}
