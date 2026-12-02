package pbac_test

import (
	"slices"
	"testing"

	laravel "go.laravel.com"
	"go.laravel.com/db"
	"go.laravel.com/db/sqlite"
	"go.laravel.com/schema"
	"go.laravel.com/str"

	"github.com/kirchDev/laravel-go-pbac"
	"github.com/kirchDev/laravel-go-pbac/migrations"
)

func TestTheMigrationsKeepTheirSharedNames(t *testing.T) {
	t.Parallel()
	want := []string{
		"0001_01_01_000001_create_roles_table",
		"0001_01_01_000002_create_permissions_table",
		"0001_01_01_000003_create_role_has_permissions_table",
		"0001_01_01_000004_create_model_has_roles_table",
	}

	registered := must(laravel.Migrations(laravel.Options{
		Drivers:  []db.Driver{sqlite.Driver},
		Packages: []laravel.Package{pbac.New()},
	}))
	names := make([]string, len(registered))
	for i, migration := range registered {
		names[i] = migration.Name
	}
	if !slices.Equal(names, want) {
		t.Fatalf("got %v, want %v", names, want)
	}
	for i, migration := range migrations.All {
		if migration.Name != want[i] {
			t.Fatalf("All[%d] is %s, want %s", i, migration.Name, want[i])
		}
	}
}

func TestTheMigrationsCreateTheIndexes(t *testing.T) {
	t.Parallel()
	for name, tc := range map[string]struct {
		organisations bool
		unique        map[string][]string
		absent        map[string][]string
	}{
		"without organisations": {
			unique: map[string][]string{
				"roles":                {"roles_name_unique"},
				"permissions":          {"permissions_name_unique"},
				"role_has_permissions": {"role_has_permissions_broad_unique", "role_has_permissions_target_unique"},
				"model_has_roles":      {"model_has_roles_role_model_unique"},
			},
			absent: map[string][]string{"roles": {"roles_organisation_foreign_key_index", "roles_global_name_unique"}},
		},
		"with organisations": {
			organisations: true,
			unique: map[string][]string{
				"roles": {"roles_global_name_unique", "roles_organisation_name_unique"},
			},
			absent: map[string][]string{"roles": {"roles_name_unique"}},
		},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			ctx := newApp(t, withConfig(func(cfg *pbac.Config) { cfg.OrganisationEnabled = tc.organisations })).Context()

			for table, indexes := range tc.unique {
				for _, index := range indexes {
					if !must(schema.HasIndex(ctx, table, index)) {
						t.Errorf("%s has no index %s", table, index)
					}
				}
			}
			for table, indexes := range tc.absent {
				for _, index := range indexes {
					if must(schema.HasIndex(ctx, table, index)) {
						t.Errorf("%s has the index %s", table, index)
					}
				}
			}
			for _, index := range []string{"role_has_permissions_role_permission_index", "role_has_permissions_target_index"} {
				if !must(schema.HasIndex(ctx, "role_has_permissions", index)) {
					t.Errorf("role_has_permissions has no index %s", index)
				}
			}
			if has := must(schema.HasColumn(ctx, "roles", "organisation_id")); has != tc.organisations {
				t.Errorf("roles.organisation_id exists: %v, want %v", has, tc.organisations)
			}
		})
	}
}

func TestAGrantNeedsBothTargetColumnsOrNeither(t *testing.T) {
	t.Parallel()
	ctx := newApp(t).Context()
	editor := role(t, ctx, "editor")
	permission := must(pbac.FindOrCreatePermission(ctx, "posts.view"))

	err := db.Table("role_has_permissions").Insert(ctx, db.Values{
		"role_id": must(editor.ID.Value()), "permission_id": must(permission.ID.Value()),
		"target_type": "post", "target_id": nil,
	})
	if err == nil {
		t.Fatal("half a target must be rejected")
	}
}

func TestCustomTablesAndColumnsWorkEndToEnd(t *testing.T) {
	t.Parallel()
	client := newApp(t, withConfig(func(cfg *pbac.Config) {
		cfg.OrganisationEnabled = true
		cfg.Tables = migrations.Tables{
			Roles: "acl_roles", Permissions: "acl_permissions",
			RoleHasPermissions: "acl_grants", ModelHasRoles: "acl_assignments",
		}
		cfg.Columns = migrations.Columns{
			RolePivotKey: "acl_role", PermissionPivotKey: "acl_permission",
			ModelMorphKey: "holder_key", TargetMorphKey: "target_key", OrganisationForeignKey: "tenant_id",
		}
	}))
	ctx := pbac.WithOrganisation(client.Context(), 5)
	user, post := &User{ID: 1}, &Post{ID: 2}

	owner := must(pbac.FindOrCreateOrganisationRole(ctx, 5, "owner"))
	check(t, owner.GivePermissionTo(ctx, "posts.view", pbac.TargetOf(post)))
	check(t, owner.GivePermissionTo(ctx, "posts.create"))
	check(t, pbac.AssignRole(ctx, user, pbac.Named("owner")))

	if !allows(t, ctx, user, "posts.view", pbac.TargetOf(post)) || !allows(t, ctx, user, "posts.create") {
		t.Fatal("the renamed tables authorize")
	}
	if names := must(pbac.PermissionNames(ctx, user)); !slices.Equal(names, []string{"posts.create"}) {
		t.Fatalf("got %v", names)
	}
	client.AssertDatabaseHas("acl_roles", db.Values{"name": "owner", "tenant_id": 5}).
		AssertDatabaseHas("acl_grants", db.Values{"acl_role": must(owner.ID.Value()), "target_type": "post", "target_key": 2}).
		AssertDatabaseHas("acl_assignments", db.Values{"model_type": "user", "holder_key": 1})
	if roles := must(pbac.Roles(ctx, user)); len(roles) != 1 || roles[0].OrganisationID.String() != "5" {
		t.Fatalf("got %v", roles)
	}
}

func TestTextKeysWorkEndToEnd(t *testing.T) {
	t.Parallel()
	for _, kind := range []pbac.KeyType{pbac.KeyUUID, pbac.KeyULID} {
		t.Run(string(kind), func(t *testing.T) {
			t.Parallel()
			client := newApp(t, withConfig(func(cfg *pbac.Config) {
				cfg.OrganisationEnabled = true
				cfg.Keys = migrations.Keys{Primary: kind, ModelMorph: kind, TargetMorph: kind, Organisation: kind}
			}))
			organisation := str.UUID7()
			ctx := pbac.WithOrganisation(client.Context(), organisation)
			member := &Member{ID: str.ULID()}
			post := pbac.Target{Type: "post", Key: pbac.TextKey(str.UUID())}

			admin := must(pbac.FindOrCreateOrganisationRole(ctx, organisation, "admin"))
			if _, isInt := admin.ID.Int(); isInt || admin.ID.IsZero() {
				t.Fatalf("got the key %v, want a generated text key", admin.ID)
			}
			check(t, admin.GivePermissionTo(ctx, "posts.view", post))
			check(t, pbac.AssignRole(ctx, member, admin))

			if !must(pbac.Allows(ctx, member, "posts.view", post)) {
				t.Fatal("the text-keyed grant allows")
			}
			if must(pbac.Allows(pbac.WithOrganisation(ctx, str.UUID7()), member, "posts.view", post)) {
				t.Fatal("another organisation is denied")
			}
			roles := must(pbac.Roles(ctx, member))
			if len(roles) != 1 || roles[0].ID != admin.ID || roles[0].OrganisationID.String() != organisation {
				t.Fatalf("got %+v, want the admin role read back with its keys", roles)
			}
			client.AssertDatabaseHas("model_has_roles", db.Values{"model_type": "team_member", "model_id": member.ID})
		})
	}
}
