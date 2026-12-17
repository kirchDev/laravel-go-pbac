package pbac_test

import (
	"errors"
	"slices"
	"testing"

	laravel "go.laravel.com"
	"go.laravel.com/db"
	"go.laravel.com/laraveltest"
	"go.laravel.com/schema"

	"github.com/kirchDev/laravel-go-pbac"
)

func inheritanceApp(t *testing.T) *laraveltest.Client {
	t.Helper()
	client := newApp(t, withConfig(func(cfg *pbac.Config) {
		cfg.InheritanceHolders = []string{"team"}
	}), laraveltest.OptionFunc(func(_ testing.TB, options *laravel.Options) {
		options.Morphs = []any{Team{}}
	}))
	check(t, schema.Create(client.Context(), "teams", func(table *schema.Blueprint) {
		table.ID()
		table.Timestamp("deleted_at").Nullable()
	}))

	return client
}

func TestMembersInheritInTheGrantedContextWhileTheirTeamLives(t *testing.T) {
	t.Parallel()
	ctx := inheritanceApp(t).Context()
	team := &Team{ID: 7}
	project := &Team{ID: 8}
	dana := &User{ID: 1}
	check(t, db.Table("teams").Insert(ctx, db.Values{"id": team.ID}))
	member := teamRole(t, ctx, team.ID, "member")
	viewer := teamRole(t, ctx, project.ID, "viewer", "projects.view")
	hold(t, ctx, dana, member)
	check(t, pbac.AssignRoleIn(ctx, viewer.Place(), team, viewer))
	check(t, pbac.AssignRoleIn(ctx, pbac.Global(), team, role(t, ctx, "operator", "projects.delete")))

	inProject := within(t, ctx, project)
	if allows(t, ctx, dana, "projects.view") || allows(t, inProject, dana, "projects.delete") {
		t.Fatal("inheritance requires the role's context and excludes global roles")
	}
	if !allows(t, inProject, dana, "projects.view") {
		t.Fatal("Dana should inherit the viewer role when only the project is active")
	}
	teamRow := db.Table("teams").WhereEq("id", team.ID)
	_, err := teamRow.Update(ctx, db.Values{"deleted_at": "2026-01-01 01:00:00"})
	check(t, err)
	if allows(t, inProject, dana, "projects.view") {
		t.Fatal("a soft-deleted team cannot grant access, even within the same request")
	}
	_, err = teamRow.Update(ctx, db.Values{"deleted_at": nil})
	check(t, err)
	if !allows(t, inProject, dana, "projects.view") {
		t.Fatal("restoring the team restores inherited access within the same request")
	}
	_, err = teamRow.Delete(ctx)
	check(t, err)
	if allows(t, inProject, dana, "projects.view") {
		t.Fatal("a missing team cannot grant access")
	}
	hold(t, ctx, dana, viewer)
	if !allows(t, inProject, dana, "projects.view") {
		t.Fatal("a dead holder must not hide a direct assignment")
	}
	check(t, pbac.RemoveRole(inProject, dana, viewer))
	check(t, schema.DropIfExists(ctx, "teams"))
	if decision, err := pbac.Inspect(inProject, dana, "projects.view"); err == nil || decision != nil {
		t.Fatalf("a failed holder lookup must return an error, got decision %v and error %v", decision, err)
	}
}

type workingGroup struct {
	ID string `db:"group_key"`
}

func (*workingGroup) MorphName() string { return "group" }
func (*workingGroup) TableName() string { return "working_groups" }

func TestInheritanceUsesRegisteredMorphsAndConfiguredKeys(t *testing.T) {
	t.Parallel()
	ctx := newApp(t, withConfig(func(cfg *pbac.Config) {
		cfg.Keys.Primary, cfg.Keys.ModelMorph = pbac.KeyULID, pbac.KeyUUID
		cfg.InheritanceHolders = []string{"group"}
		cfg.Columns.RolePivotKey, cfg.Columns.ModelMorphKey = "assigned_role", "subject_key"
	}), laraveltest.OptionFunc(func(_ testing.TB, options *laravel.Options) {
		options.Morphs = []any{&workingGroup{}}
	})).Context()
	check(t, schema.Create(ctx, "working_groups", func(table *schema.Blueprint) {
		table.UUID("group_key").Primary()
	}))
	group := &workingGroup{ID: "0190c3e2-7b3a-7cc0-8f00-000000000001"}
	unknown := &pbac.Target{Type: "unknown", Key: pbac.TextKey(group.ID)}
	dana := &Member{ID: "0190c3e2-7b3a-7cc0-8f00-000000000002"}
	kai := &Member{ID: "0190c3e2-7b3a-7cc0-8f00-000000000003"}
	check(t, db.Table("working_groups").Insert(ctx, db.Values{"group_key": group.ID}))
	lead := must(pbac.FindOrCreateRoleIn(ctx, pbac.In(group), "lead"))
	member := must(pbac.FindOrCreateRoleIn(ctx, pbac.In(unknown), "member"))
	viewer := teamRole(t, ctx, 8, "viewer", "projects.view")
	check(t, pbac.AssignRoleIn(ctx, lead.Place(), dana, lead))
	check(t, pbac.AssignRoleIn(ctx, member.Place(), kai, member))
	check(t, pbac.AssignRoleIn(ctx, viewer.Place(), group, pbac.OnlyForRole(viewer, lead)))
	check(t, pbac.AssignRoleIn(ctx, viewer.Place(), unknown, viewer))

	inProject := within(t, ctx, &Team{ID: 8})
	if !must(pbac.Allows(inProject, dana, "projects.view")) || must(pbac.Allows(inProject, kai, "projects.view")) {
		t.Fatal("only the registered morph with a live row should pass on its role")
	}
}

func TestCommandsLimitAnAssignmentToMembersWithTheNamedRole(t *testing.T) {
	t.Parallel()
	client := inheritanceApp(t)
	ctx := client.Context()
	dana, ali := &User{ID: 1}, &User{ID: 2}
	check(t, db.Table("teams").Insert(ctx, db.Values{"id": 7}))
	hold(t, ctx, dana, teamRole(t, ctx, 7, "lead"))
	hold(t, ctx, ali, teamRole(t, ctx, 7, "member"))
	teamRole(t, ctx, 8, "editor", "projects.edit")
	inProject := within(t, ctx, &Team{ID: 8})
	const place = " --type=team --context-type=team --context-id=8"
	const assignment = place + " --only-for-role=lead 7 editor"

	client.Command("pbac:role:assign" + assignment).AssertSuccessful()
	client.Command("pbac:role:assign" + assignment).AssertSuccessful()
	if !allows(t, inProject, dana, "projects.edit") || allows(t, inProject, ali, "projects.edit") {
		t.Fatal("only the lead inherits the restricted assignment")
	}
	client.Command("pbac:role:revoke" + place + " --only-for-role= 7 editor").AssertFailed()
	if !allows(t, inProject, dana, "projects.edit") {
		t.Fatal("an empty limit must leave the assignment in place")
	}
	client.Command("pbac:role:assign" + place + " 7 editor").AssertSuccessful()
	client.Command("pbac:role:revoke" + assignment).AssertSuccessful()
	// The commands run in their own application scopes.
	pbac.ForgetCached(ctx)
	if !allows(t, inProject, ali, "projects.edit") {
		t.Fatal("revoking a restricted assignment must leave the unrestricted one")
	}
	client.Command("pbac:role:assign" + assignment).AssertSuccessful()
	client.Command("pbac:role:revoke" + place + " 7 editor").AssertSuccessful()
	if allows(t, inProject, dana, "projects.edit") || allows(t, inProject, ali, "projects.edit") {
		t.Fatal("revoking without a limit must remove both assignments")
	}
}

func TestRoleReadersFollowOneMembershipHop(t *testing.T) {
	t.Parallel()
	ctx := inheritanceApp(t).Context()
	team, project, subgroup := &Team{ID: 7}, &Team{ID: 8}, &Team{ID: 9}
	dana, kai := &User{ID: 1}, &User{ID: 2}
	check(t, db.Table("teams").Insert(ctx, db.Values{"id": team.ID}, db.Values{"id": subgroup.ID}))
	member := teamRole(t, ctx, team.ID, "member")
	viewer := teamRole(t, ctx, project.ID, "viewer", "projects.view", "projects.list")
	hold(t, ctx, dana, member, role(t, ctx, "reader", "projects.view"))
	hold(t, ctx, kai, teamRole(t, ctx, subgroup.ID, "member"))
	check(t, pbac.AssignRoleIn(ctx, member.Place(), subgroup, member))
	check(t, pbac.AssignRoleIn(ctx, viewer.Place(), team, viewer))
	target := pbac.TargetOf(&Post{ID: 23}).Within(project)
	check(t, viewer.GivePermissionTo(ctx, "projects.download", target))

	inProject := within(t, ctx, project)
	if !must(pbac.HasRole(inProject, dana, viewer)) || must(pbac.HasRoleIn(ctx, viewer.Place(), kai, viewer)) {
		t.Error("HasRole should follow direct membership for Dana and stop before the second hop for Kai")
	}
	if got := must(pbac.PermissionNames(inProject, dana)); !slices.Equal(got, []string{"projects.list", "projects.view"}) {
		t.Errorf("PermissionNames returned %v, want distinct sorted untargeted permissions", got)
	}
	if got := roleNames(must(pbac.Roles(inProject, dana))); !slices.Equal(got, []string{"member", "reader"}) {
		t.Errorf("Roles returned %v, want Dana's direct roles", got)
	}
	decision := must(pbac.Inspect(inProject, dana, "projects.download", target))
	if !decision.Allowed() || allows(t, inProject, kai, "projects.download", target) ||
		allows(t, inProject, dana, "projects.download", target.Within(team)) {
		t.Error("the inherited grant should require the matching target, record context and direct membership")
	}
	grant := decision.Trace().All()[0]
	if grant.Step != "role_permission_grant" ||
		!slices.Contains(grant.Context, pbac.Field{Key: "holder_type", Value: "team"}) ||
		!slices.Contains(grant.Context, pbac.Field{Key: "holder_id", Value: "7"}) {
		t.Errorf("expected the trace to identify team:7, got %+v", grant)
	}
}

func TestSyncReplacesRestrictedAssignmentsAndRejectsAnInvalidLimit(t *testing.T) {
	t.Parallel()
	ctx := inheritanceApp(t).Context()
	team := &Team{ID: 7}
	dana, ali := &User{ID: 1}, &User{ID: 2}
	check(t, db.Table("teams").Insert(ctx, db.Values{"id": team.ID}))
	lead := teamRole(t, ctx, team.ID, "lead")
	member := teamRole(t, ctx, team.ID, "member")
	viewer := teamRole(t, ctx, 8, "viewer", "projects.view")
	foreign := teamRole(t, ctx, 8, "lead")
	global := role(t, ctx, "operator")
	hold(t, ctx, dana, lead)
	hold(t, ctx, ali, member)
	check(t, pbac.AssignRoleIn(ctx, pbac.Global(), team, global))
	leadOnly := pbac.OnlyForRole(viewer, lead)
	check(t, pbac.AssignRoleIn(ctx, viewer.Place(), team, leadOnly, pbac.OnlyForRole(viewer, member)))
	inProject := within(t, ctx, &Team{ID: 8})
	if !allows(t, inProject, dana, "projects.view") || !allows(t, inProject, ali, "projects.view") {
		t.Fatal("different restricted assignments can coexist")
	}
	if !must(pbac.HasRoleIn(ctx, viewer.Place(), team, viewer)) {
		t.Fatal("the team holds the role directly regardless of its limits")
	}
	var roleNotFound *pbac.RoleNotFoundError
	if err := pbac.SyncRoles(inProject, team, leadOnly, pbac.OnlyForRole(viewer, foreign)); !errors.As(err, &roleNotFound) {
		t.Fatalf("sync with a limit from another context returned %v", err)
	}
	var invalidLimit *pbac.InvalidRoleLimitError
	if err := pbac.AssignRoleIn(ctx, pbac.Global(), team, pbac.OnlyForRole(global, lead)); !errors.As(err, &invalidLimit) {
		t.Fatalf("assigning a restricted global role returned %v", err)
	}
	if !allows(t, inProject, ali, "projects.view") {
		t.Fatal("an invalid sync must leave every assignment in place")
	}
	check(t, pbac.SyncRoles(inProject, team, leadOnly))
	if !allows(t, inProject, dana, "projects.view") || allows(t, inProject, ali, "projects.view") ||
		!must(pbac.HasRoleIn(ctx, pbac.Global(), team, global)) {
		t.Fatal("sync should retain the requested limit and preserve roles in other places")
	}
	check(t, lead.Delete(ctx))
	if got := roleNames(must(pbac.Roles(ctx, team))); !slices.Equal(got, []string{"operator"}) {
		t.Fatalf("deleting the limiting role must remove assignments restricted to it, got %v", got)
	}
}
