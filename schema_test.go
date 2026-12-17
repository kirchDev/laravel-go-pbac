package pbac_test

import (
	"slices"
	"testing"

	"go.laravel.com/db"
	"go.laravel.com/str"

	pbac "github.com/kirchDev/laravel-go-pbac"
	"github.com/kirchDev/laravel-go-pbac/migrations"
)

func TestCustomTablesAndColumnsWorkEndToEnd(t *testing.T) {
	t.Parallel()
	client := newApp(t, withConfig(func(cfg *pbac.Config) {
		cfg.Tables = migrations.Tables{
			Roles: "acl_roles", Permissions: "acl_permissions",
			RoleHasPermissions: "acl_grants", ModelHasRoles: "acl_assignments",
			Policies: "acl_policies", PolicyHasPermissions: "acl_policy_permissions", AssignmentLocks: "acl_locks",
		}
		cfg.Columns = migrations.Columns{
			RolePivotKey: "acl_role", PermissionPivotKey: "acl_permission",
			ModelMorphKey: "holder_key", TargetMorphKey: "target_key",
		}
	}))
	team := &Team{ID: 5}
	ctx := within(t, client.Context(), team)
	user, post := &User{ID: 1}, &Post{ID: 2}

	owner := must(pbac.FindOrCreateRoleIn(ctx, pbac.In(team), "owner"))
	check(t, owner.GivePermissionTo(ctx, "posts.view", pbac.TargetOf(post)))
	check(t, owner.GivePermissionTo(ctx, "posts.create"))
	check(t, pbac.AssignRole(ctx, user, pbac.Named("owner")))

	if !allows(t, ctx, user, "posts.view", pbac.TargetOf(post)) || !allows(t, ctx, user, "posts.create") {
		t.Fatal("the renamed tables authorize")
	}
	if names := must(pbac.PermissionNames(ctx, user)); !slices.Equal(names, []string{"posts.create"}) {
		t.Fatalf("got %v", names)
	}
	client.AssertDatabaseHas("acl_roles", db.Values{"name": "owner", "context_type": "team", "context_id": "5"}).
		AssertDatabaseHas("acl_grants", db.Values{"acl_role": must(owner.ID.Value()), "target_type": "post", "target_key": 2}).
		AssertDatabaseHas("acl_assignments", db.Values{"model_type": "user", "holder_key": 1}).
		AssertDatabaseCount("acl_locks", 1).
		AssertDatabaseCount("acl_policies", 0).
		AssertDatabaseCount("acl_policy_permissions", 0)
	if roles := must(pbac.Roles(ctx, user)); len(roles) != 1 || roles[0].Place().String() != "team:5" {
		t.Fatalf("got %v", roles)
	}
}

func TestTextKeysWorkEndToEnd(t *testing.T) {
	t.Parallel()
	for _, kind := range []pbac.KeyType{pbac.KeyUUID, pbac.KeyULID} {
		t.Run(string(kind), func(t *testing.T) {
			t.Parallel()
			client := newApp(t, withConfig(func(cfg *pbac.Config) {
				cfg.Keys = migrations.Keys{Primary: kind, ModelMorph: kind, TargetMorph: kind}
			}))
			tenant := &pbac.Target{Type: "tenant", Key: pbac.TextKey(str.UUID7())}
			ctx := within(t, client.Context(), tenant)
			newKey := str.UUID7
			if kind == pbac.KeyULID {
				newKey = str.ULID
			}
			member := &Member{ID: newKey()}
			post := pbac.Target{Type: "post", Key: pbac.TextKey(newKey())}

			admin := must(pbac.FindOrCreateRoleIn(ctx, pbac.In(tenant), "admin"))
			if _, isInt := admin.ID.Int(); isInt || admin.ID.IsZero() {
				t.Fatalf("got the key %v, want a generated text key", admin.ID)
			}
			check(t, admin.GivePermissionTo(ctx, "posts.view", post))
			check(t, pbac.AssignRole(ctx, member, admin))

			if !must(pbac.Allows(ctx, member, "posts.view", post)) {
				t.Fatal("the text-keyed grant allows")
			}
			other := within(t, client.Context(), &pbac.Target{Type: "tenant", Key: pbac.TextKey(str.UUID7())})
			if must(pbac.Allows(other, member, "posts.view", post)) {
				t.Fatal("another tenant is denied")
			}
			roles := must(pbac.Roles(ctx, member))
			if len(roles) != 1 || roles[0].ID != admin.ID || roles[0].Place().String() != tenant.String() {
				t.Fatalf("got %+v, want the admin role read back with its keys", roles)
			}
			client.AssertDatabaseHas("model_has_roles", db.Values{"model_type": "team_member", "model_id": member.ID})
		})
	}
}
