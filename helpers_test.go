package pbac_test

import (
	"context"
	"testing"

	laravel "go.laravel.com"
	"go.laravel.com/db"
	"go.laravel.com/db/sqlite"
	"go.laravel.com/laraveltest"

	"github.com/kirchDev/laravel-go-pbac"
)

// User holds roles in the tests; its morph type is user.
type User struct {
	ID   int64
	Name string
}

// Post is a model a grant may target; its morph type is post.
type Post struct {
	ID int64
}

// Member has a UUID key and a morph type of its own.
type Member struct {
	ID string
}

func (Member) MorphName() string { return "team_member" }

// newApp builds an application with the package installed on a fresh
// in-memory SQLite database.
func newApp(t testing.TB, with ...laraveltest.Option) *laraveltest.Client {
	t.Helper()

	with = append([]laraveltest.Option{
		laraveltest.Env(map[string]string{"DATABASE_URL": "sqlite::memory:"}),
		laraveltest.RefreshDatabase,
	}, with...)

	return laraveltest.New(t, laravel.Options{
		Drivers:  []db.Driver{sqlite.Driver},
		Packages: []laravel.Package{pbac.New()},
	}, with...)
}

// withConfig installs the package with change applied to its settings.
func withConfig(change func(cfg *pbac.Config)) laraveltest.Option {
	return laraveltest.OptionFunc(func(_ testing.TB, options *laravel.Options) {
		options.Packages = []laravel.Package{pbac.New(change)}
	})
}

// withOrganisations turns organisations on.
var withOrganisations = withConfig(func(cfg *pbac.Config) { cfg.OrganisationEnabled = true })

// must returns v, or panics with err, which fails the test with the stack
// of the call that failed.
func must[T any](v T, err error) T {
	if err != nil {
		panic(err)
	}

	return v
}

func check(t testing.TB, err error) {
	t.Helper()
	if err != nil {
		t.Fatal(err)
	}
}

// role finds or creates the global role name and grants it permissions.
func role(t testing.TB, ctx context.Context, name string, permissions ...string) pbac.Role {
	t.Helper()
	r := must(pbac.FindOrCreateRole(ctx, name))
	for _, permission := range permissions {
		check(t, r.GivePermissionTo(ctx, permission))
	}

	return r
}

func allows(t testing.TB, ctx context.Context, user *User, ability string, target ...pbac.Target) bool {
	t.Helper()

	return must(pbac.Allows(ctx, user, ability, target...))
}
