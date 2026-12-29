package pbac_test

import (
	"context"
	"strconv"
	"testing"

	laravel "go.laravel.com"
	"go.laravel.com/auth"
	"go.laravel.com/config"
	"go.laravel.com/laraveltest"
	"go.laravel.com/routing"
	"go.laravel.com/web"

	"github.com/kirchDev/laravel-go-pbac"
)

// APIUser logs in with a session or a personal access token.
type APIUser struct {
	ID int64
}

func (u APIUser) AuthIdentifier() string  { return strconv.FormatInt(u.ID, 10) }
func (APIUser) AuthPassword() string      { return "" }
func (APIUser) AuthRememberToken() string { return "" }
func (APIUser) MorphName() string         { return "user" }

// exportReport is the policy the integration guide shows: the token's scope
// first, then the user's own permission.
func exportReport() auth.Ability[APIUser] {
	return func(ctx context.Context, user *APIUser) error {
		if !auth.TokenCanFor(ctx, user, "reports:read") {
			return auth.Deny("This token cannot read reports.")
		}

		return pbac.Ability[APIUser]("reports.export")(ctx, user)
	}
}

func TestATokenScopeNarrowsAGrantWithoutReplacingIt(t *testing.T) {
	t.Parallel()
	client := newApp(t, laraveltest.OptionFunc(func(_ testing.TB, options *laravel.Options) {
		options.Routes.Web = func(route *routing.Router, _ *config.Config) {
			route.Get("/report", func(r *web.Request) *web.Response {
				if err := auth.Authorize(r, exportReport()); err != nil {
					return web.Fail(err)
				}

				return web.Text("report")
			})
			route.Get("/can", func(r *web.Request) *web.Response {
				allowed, err := exportReport().Allowed(r)
				if err != nil {
					return web.Fail(err)
				}

				return web.Text(strconv.FormatBool(allowed))
			})
		}
	}))
	ctx := client.Context()
	member, outsider := &APIUser{ID: 1}, &APIUser{ID: 2}
	hold(t, ctx, &User{ID: 1}, role(t, ctx, "analyst", "reports.export"))

	client.ActingAs(member).Get("/report").AssertOK()
	client.ActingAs(member).WithScopes("reports:read").Get("/report").AssertOK()
	client.ActingAs(member).WithScopes("orders:read").Get("/report").AssertForbidden()
	client.ActingAs(outsider).WithScopes("reports:read").Get("/report").AssertForbidden()

	client.ActingAs(member).Get("/can").AssertSee("true")
	client.ActingAs(outsider).Get("/can").AssertSee("false")
}
