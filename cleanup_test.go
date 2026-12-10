package pbac_test

import (
	"context"
	"errors"
	"strings"
	"testing"

	"go.laravel.com/db"
	"go.laravel.com/model"
	"go.laravel.com/schema"
	"go.laravel.com/str"

	"github.com/kirchDev/laravel-go-pbac"
)

type cleanupTeam struct{ ID int64 }

func (*cleanupTeam) TableName() string { return "cleanup_teams" }
func (*cleanupTeam) MorphName() string { return "cleanup_team" }

func (team *cleanupTeam) Deleting(ctx context.Context) error {
	return pbac.CleanupModel(ctx, team)
}

func TestCleanupModelRemovesOnlyTheMatchingContextRoles(t *testing.T) {
	t.Parallel()
	ctx := newApp(t, withConfig(func(cfg *pbac.Config) {
		cfg.Keys.Primary, cfg.Keys.ModelMorph, cfg.Keys.TargetMorph = pbac.KeyUUID, pbac.KeyUUID, pbac.KeyUUID
		cfg.Tables.Roles, cfg.Tables.ModelHasRoles = "acl_roles", "acl_assignments"
		cfg.Columns.ModelMorphKey = "holder_key"
	})).Context()
	key := pbac.TextKey(str.UUID7())
	deleted := &pbac.Target{Type: "team", Key: key}
	sameKey := &pbac.Target{Type: "project", Key: key}
	sameType := &pbac.Target{Type: "team", Key: pbac.TextKey(str.UUID7())}
	member := &Member{ID: str.UUID7()}
	for _, target := range []*pbac.Target{deleted, sameKey, sameType} {
		viewer := must(pbac.FindOrCreateRoleIn(ctx, pbac.In(target), "viewer"))
		check(t, viewer.GivePermissionTo(ctx, "projects.view"))
		check(t, pbac.AssignRoleIn(ctx, viewer.Place(), member, viewer))
	}
	contextual := must(pbac.FindRoleIn(ctx, pbac.In(deleted), pbac.Named("viewer")))
	outside := must(pbac.FindRoleIn(ctx, pbac.In(sameType), pbac.Named("viewer")))
	check(t, pbac.AssignRoleIn(ctx, outside.Place(), deleted, pbac.OnlyForRole(outside, contextual)))
	global := role(t, ctx, "operator")
	check(t, global.GivePermissionTo(ctx, "projects.view", *deleted))
	check(t, pbac.AssignRoleIn(ctx, pbac.Global(), deleted, global))
	check(t, pbac.AssignRoleIn(ctx, pbac.Global(), sameKey, global))

	check(t, pbac.CleanupModel(ctx, deleted))
	var missing *pbac.RoleNotFoundError
	if _, err := pbac.FindRoleIn(ctx, contextual.Place(), contextual); !errors.As(err, &missing) {
		t.Fatalf("the deleted context's role should be gone, got %v", err)
	}
	if must(contextual.HasPermissionTo(ctx, "projects.view")) {
		t.Fatal("the deleted role should lose its grant")
	}
	if roles := must(pbac.Roles(ctx, member)); len(roles) != 2 {
		t.Fatalf("the member should keep both unrelated roles, got %v", roles)
	}
	for _, target := range []*pbac.Target{sameKey, sameType} {
		if !must(pbac.Allows(within(t, ctx, target), member, "projects.view")) {
			t.Fatalf("the member lost access in %s", target)
		}
	}
	if len(must(pbac.Roles(ctx, deleted))) != 0 || !must(pbac.HasRoleIn(ctx, pbac.Global(), sameKey, global)) {
		t.Fatal("cleanup should remove assignments only for the matching holder")
	}
	if !must(global.HasPermissionTo(ctx, "projects.view", *deleted)) {
		t.Fatal("the global role should keep its grant targeting the deleted model")
	}
}

func TestCleanupModelRemovesContextPoliciesAndTheirPermissionLinks(t *testing.T) {
	t.Parallel()
	const ability = "projects.view"
	client := newApp(t, withConfig(func(cfg *pbac.Config) {
		cfg.Tables.Policies, cfg.Tables.PolicyHasPermissions = "acl_policies", "acl_policy_permissions"
		cfg.Columns.PermissionPivotKey = "permission_key"
		cfg.Policies = map[string]pbac.AccessPolicy{
			"public": func(context.Context, any, string, []pbac.Target, any) (pbac.PolicyResult, error) {
				return pbac.PolicyAllow, nil
			},
		}
	}))
	ctx := client.Context()
	deleted, other := &Team{ID: 7}, &Team{ID: 8}
	user := &User{ID: 1}
	must(pbac.FindOrCreatePermission(ctx, ability))
	settings := pbac.PolicySettings{Name: "public", Audience: pbac.PolicyUsers, Permissions: []string{ability}, Context: deleted}
	must(pbac.CreatePolicyEntry(ctx, settings))
	disabled := must(pbac.CreatePolicyEntry(ctx, settings))
	check(t, pbac.SetPolicyEntryEnabled(ctx, disabled, false))
	settings.Context = other
	must(pbac.CreatePolicyEntry(ctx, settings))
	inDeleted, inOther := within(t, ctx, deleted), within(t, ctx, other)
	if !allows(t, inDeleted, user, ability) || !allows(t, inOther, user, ability) {
		t.Fatal("an enabled policy should allow access in both contexts")
	}

	target := pbac.TargetOf(deleted)
	check(t, pbac.CleanupModel(ctx, &target))
	check(t, pbac.CleanupModel(ctx, &target))
	if allows(t, inDeleted, user, ability) || !allows(t, inOther, user, ability) {
		t.Fatal("only the unrelated context should still be allowed after cleanup")
	}
	client.AssertDatabaseCount("acl_policies", 1).
		AssertDatabaseCount("acl_policy_permissions", 1).
		AssertDatabaseCount("permissions", 1)
}

func TestCleanupModelRequiresATypeAndKey(t *testing.T) {
	t.Parallel()
	for _, target := range []*pbac.Target{
		{Key: pbac.IntKey(1)},
		{Type: "team"},
		{Type: "team", Key: pbac.TextKey("")},
	} {
		var invalid *pbac.InvalidContextError
		if err := pbac.CleanupModel(t.Context(), target); !errors.As(err, &invalid) {
			t.Errorf("cleanup of %s should return a typed identity error, got %v", target, err)
		}
	}
}

func TestModelDeleteClearsAssignmentsBeforeKeyReuse(t *testing.T) {
	t.Parallel()
	client := newApp(t)
	ctx := client.Context()
	check(t, schema.Create(ctx, "cleanup_teams", func(table *schema.Blueprint) {
		table.ID()
		table.Timestamp("deleted_at").Nullable()
	}))
	team := &cleanupTeam{ID: 7}
	check(t, db.Table("cleanup_teams").Insert(ctx, db.Values{"id": team.ID}))
	operator := role(t, ctx, "operator", "projects.delete")
	check(t, pbac.AssignRoleIn(ctx, pbac.Global(), team, operator))
	if !must(pbac.Allows(ctx, team, "projects.delete")) {
		t.Fatal("the team should have its assigned permission before deletion")
	}
	must(db.Table("cleanup_teams").WhereEq("id", team.ID).Update(ctx, db.Values{"deleted_at": "2026-01-01 01:00:00"}))
	if !must(pbac.HasRoleIn(ctx, pbac.Global(), team, operator)) {
		t.Fatal("a soft delete should keep the team's assignment")
	}

	check(t, model.Delete(ctx, team))
	client.AssertDatabaseCount("pbac_assignment_locks", 0)
	check(t, db.Table("cleanup_teams").Insert(ctx, db.Values{"id": team.ID}))
	if must(pbac.Allows(ctx, &cleanupTeam{ID: team.ID}, "projects.delete")) {
		t.Fatal("the replacement team inherited the deleted team's access")
	}
}

func TestCleanupFailureRollsBackTheModelDelete(t *testing.T) {
	t.Parallel()
	client := newApp(t, withConfig(func(cfg *pbac.Config) {
		cfg.Tables.AssignmentLocks = "acl_locks"
	}))
	ctx := client.Context()
	check(t, schema.Create(ctx, "cleanup_teams", func(table *schema.Blueprint) {
		table.ID()
	}))
	team := &cleanupTeam{ID: 7}
	check(t, db.Table("cleanup_teams").Insert(ctx, db.Values{"id": team.ID}))
	operator := role(t, ctx, "operator", "projects.delete")
	check(t, pbac.AssignRoleIn(ctx, pbac.Global(), team, operator))
	viewer := must(pbac.FindOrCreateRoleIn(ctx, pbac.In(team), "viewer"))
	const failure = "cleanup lock deletion refused"
	must(db.Exec(ctx, `CREATE TRIGGER keep_acl_lock BEFORE DELETE ON acl_locks
		BEGIN SELECT RAISE(ABORT, 'cleanup lock deletion refused'); END`))

	if err := model.Delete(ctx, team); err == nil || !strings.Contains(err.Error(), failure) {
		t.Fatalf("the model delete should return the cleanup error, got %v", err)
	}
	must(model.Find[cleanupTeam](ctx, team.ID))
	must(pbac.FindRoleIn(ctx, viewer.Place(), viewer))
	if !must(pbac.HasRoleIn(ctx, pbac.Global(), team, operator)) {
		t.Fatal("the cleanup failure should roll back the assignment deletion")
	}
	client.AssertDatabaseCount("acl_locks", 1)
}
