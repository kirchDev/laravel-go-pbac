package pbac_test

import (
	"context"
	"errors"
	"path/filepath"
	"strings"
	"testing"

	"go.laravel.com/db"
	"go.laravel.com/db/sqlite"
	"go.laravel.com/model"
	"go.laravel.com/schema"

	"github.com/kirchDev/laravel-go-pbac"
	"github.com/kirchDev/laravel-go-pbac/migrations"
)

func TestGrantValidatesTheTargetBeforeWriting(t *testing.T) {
	t.Parallel()
	client := newApp(t)
	ctx := client.Context()
	editor := role(t, ctx, "editor")
	valid, alias := pbac.TargetOf(&Post{ID: 1}), pbac.Target{Type: "post", Key: pbac.TextKey("01")}
	var invalid *pbac.InvalidMorphKeyError
	if err := editor.GivePermissionTo(ctx, "posts.edit", alias); !errors.As(err, &invalid) {
		t.Fatalf("giving a grant to an incompatible target returned %v", err)
	}
	client.AssertDatabaseCount("permissions", 0).AssertDatabaseCount("role_has_permissions", 0)
	check(t, editor.GivePermissionTo(ctx, "posts.edit", valid))
	if must(editor.HasPermissionTo(ctx, "posts.edit", alias)) {
		t.Fatal("an incompatible target matched a different key")
	}
	if err := editor.RevokePermissionTo(ctx, "posts.edit", alias); !errors.As(err, &invalid) {
		t.Fatalf("revoking a grant for an incompatible target returned %v", err)
	}
	if !must(editor.HasPermissionTo(ctx, "posts.edit", valid)) {
		t.Fatal("the grant for the exact key should remain")
	}
}

func TestDraftsWithPreassignedKeysCannotChangeGrantsOrAssignments(t *testing.T) {
	t.Parallel()
	client := newApp(t)
	ctx := client.Context()
	editor := role(t, ctx, "editor")
	target, holder := pbac.TargetOf(&Post{ID: 1}), pbac.TargetOf(&User{ID: 1})
	draftTarget, draftHolder := target.Draft(), holder.Draft()
	var invalid *pbac.InvalidContextError
	if err := editor.GivePermissionTo(ctx, "posts.edit", draftTarget); !errors.As(err, &invalid) {
		t.Fatalf("giving a grant to a draft returned %v", err)
	}
	client.AssertDatabaseCount("permissions", 0).AssertDatabaseCount("role_has_permissions", 0)
	if err := pbac.AssignRoleIn(ctx, pbac.Global(), &draftHolder, editor); !errors.As(err, &invalid) {
		t.Fatalf("assigning a role to a draft returned %v", err)
	}
	client.AssertDatabaseCount("model_has_roles", 0).AssertDatabaseCount("pbac_assignment_locks", 0)

	check(t, editor.GivePermissionTo(ctx, "posts.edit", target))
	check(t, pbac.AssignRoleIn(ctx, pbac.Global(), &holder, editor))
	if err := editor.RevokePermissionTo(ctx, "posts.edit", draftTarget); !errors.As(err, &invalid) {
		t.Fatalf("revoking a draft's grant returned %v", err)
	}
	if err := pbac.RemoveRoleIn(ctx, pbac.Global(), &draftHolder, editor); !errors.As(err, &invalid) {
		t.Fatalf("removing a draft's role returned %v", err)
	}
	if err := pbac.SyncRolesIn(ctx, pbac.Global(), &draftHolder); !errors.As(err, &invalid) {
		t.Fatalf("syncing a draft's roles returned %v", err)
	}
	if must(editor.HasPermissionTo(ctx, "posts.edit", draftTarget)) {
		t.Fatal("a draft matched a grant for the stored key")
	}
	if !must(editor.HasPermissionTo(ctx, "posts.edit", target)) || !must(pbac.HasRoleIn(ctx, pbac.Global(), &holder, editor)) {
		t.Fatal("draft operations changed access for the stored key")
	}
}

func TestGrantFailureLeavesNoPermissionBehind(t *testing.T) {
	t.Parallel()
	client := newApp(t)
	ctx := client.Context()
	editor := role(t, ctx, "editor")
	must(db.Exec(ctx, `CREATE TRIGGER reject_grant BEFORE INSERT ON role_has_permissions
		BEGIN SELECT RAISE(ABORT, 'grant refused'); END`))
	if err := editor.GivePermissionTo(ctx, "posts.edit"); err == nil || !strings.Contains(err.Error(), "grant refused") {
		t.Fatalf("expected the grant to fail, got %v", err)
	}
	if permission := must(pbac.FindPermission(ctx, "posts.edit")); permission != nil {
		t.Fatalf("a permission remained after its grant was rolled back: %+v", permission)
	}
}

func TestSQLiteUUIDMorphKeysKeepTheirSpelling(t *testing.T) {
	t.Parallel()
	ctx := newApp(t, withConfig(func(cfg *pbac.Config) {
		cfg.Keys.ModelMorph, cfg.Keys.TargetMorph = pbac.KeyUUID, pbac.KeyUUID
	})).Context()
	key := "0190C3E2-7B3A-7CC0-8F00-00000000000A"
	holder := &pbac.Target{Type: "user", Key: pbac.TextKey(key)}
	target := &pbac.Target{Type: "post", Key: pbac.TextKey(key)}
	otherHolder := &pbac.Target{Type: holder.Type, Key: pbac.TextKey(strings.ToLower(key))}
	otherTarget := &pbac.Target{Type: target.Type, Key: otherHolder.Key}
	editor := role(t, ctx, "editor")
	check(t, pbac.AssignRoleIn(ctx, pbac.Global(), holder, editor))
	check(t, editor.GivePermissionTo(ctx, "posts.edit", *target))
	check(t, pbac.RemoveRoleIn(ctx, pbac.Global(), otherHolder, editor))
	check(t, editor.RevokePermissionTo(ctx, "posts.edit", *otherTarget))
	check(t, pbac.CleanupModel(ctx, otherTarget))
	if !must(pbac.HasRoleIn(ctx, pbac.Global(), holder, editor)) || !must(editor.HasPermissionTo(ctx, "posts.edit", *target)) {
		t.Fatal("SQLite UUID operations matched a different spelling")
	}
}

func TestMissingPermissionChecksLeaveTheCatalogAlone(t *testing.T) {
	t.Parallel()
	client := newApp(t)
	ctx := client.Context()
	editor := role(t, ctx, "editor")
	if must(editor.HasPermissionTo(ctx, "missing")) {
		t.Fatal("a missing permission should be absent")
	}
	check(t, editor.RevokePermissionTo(ctx, "missing"))
	client.AssertDatabaseCount("permissions", 0)
	var missing *pbac.RoleNotFoundError
	if _, err := (pbac.Role{}).HasPermissionTo(ctx, "missing"); !errors.As(err, &missing) {
		t.Fatalf("checking a grant on a role without a key returned %v", err)
	}
	if err := (pbac.Role{}).RevokePermissionTo(ctx, "missing"); !errors.As(err, &missing) {
		t.Fatalf("revoking a grant on a role without a key returned %v", err)
	}
}

func TestRoleAndGrantLookupsReadTheWriter(t *testing.T) {
	t.Parallel()
	ctx := newApp(t).Context()
	dir := t.TempDir()
	writerURL := "sqlite://" + filepath.Join(dir, "writer.sqlite")
	replicaURL := "sqlite://" + filepath.Join(dir, "replica.sqlite")
	open := func(cfg db.Config) *db.DB {
		conn := must(db.Open(cfg, sqlite.Driver))
		t.Cleanup(func() { check(t, conn.Close()) })

		return conn
	}
	writer := open(db.Config{URL: writerURL})
	replica := open(db.Config{URL: replicaURL})
	for _, conn := range []*db.DB{writer, replica} {
		must((db.Migrator{DB: conn, Migrations: migrations.All}).Migrate(ctx))
	}
	must(pbac.FindOrCreatePermission(replica.Context(ctx), "posts.edit"))
	replicated := open(db.Config{URL: writerURL, ReadHosts: []string{replicaURL}})
	ctx = replicated.Context(ctx)
	must(pbac.FindOrCreatePermission(db.Writer(ctx), "other"))
	editor := role(t, db.Writer(ctx), "editor", "posts.edit")
	if found := must(db.Table("roles").Count(ctx)); found != 0 {
		t.Fatalf("the replica unexpectedly has %d roles", found)
	}
	for _, ref := range []pbac.RoleRef{pbac.Named("editor"), pbac.RoleKey(editor.ID)} {
		if found := must(pbac.FindRoleIn(ctx, pbac.Global(), ref)); found.ID != editor.ID {
			t.Fatalf("the role lookup returned %+v, want %+v", found, editor)
		}
	}
	if !must(editor.HasPermissionTo(ctx, "posts.edit")) {
		t.Fatal("the current grant is only on the writer and should be found")
	}
	check(t, editor.RevokePermissionTo(ctx, "posts.edit"))
	if must(editor.HasPermissionTo(ctx, "posts.edit")) {
		t.Fatal("revocation used the replica's older permission key")
	}
}

func TestRoleAndPermissionValuesStayOnTheirOriginalConnection(t *testing.T) {
	t.Parallel()
	first := newApp(t).Context()
	reader := role(t, first, "reader", "posts.view")
	foreignPermission := must(pbac.FindPermission(first, "posts.view"))
	conn := must(db.Open(db.Config{URL: "sqlite::memory:"}, sqlite.Driver))
	t.Cleanup(func() { check(t, conn.Close()) })
	must((db.Migrator{DB: conn, Migrations: migrations.All}).Migrate(first))
	second := conn.Context(first)
	editor := role(t, second, "editor", "posts.edit")
	if reader.ID != editor.ID {
		t.Fatal("the test requires equal role keys on separate databases")
	}
	user := &User{ID: 1}
	hold(t, second, user, editor)

	var missingRole *pbac.RoleNotFoundError
	for _, write := range []func() error{
		func() error { return pbac.AssignRoleIn(second, pbac.Global(), user, reader) },
		func() error { return pbac.SyncRolesIn(second, pbac.Global(), user, reader) },
		func() error { return pbac.RemoveRoleIn(second, pbac.Global(), user, reader) },
		func() error { return reader.GivePermissionTo(second, "posts.view") },
		func() error { return reader.RevokePermissionTo(second, "posts.edit") },
		func() error { return reader.Delete(second) },
	} {
		if err := write(); !errors.As(err, &missingRole) {
			t.Errorf("a role from another connection returned %v", err)
		}
	}
	if must(reader.HasPermissionTo(second, "posts.edit")) {
		t.Fatal("the foreign role checked a local role's grant")
	}
	var missingPermission *pbac.PermissionNotFoundError
	if err := foreignPermission.Delete(second); !errors.As(err, &missingPermission) {
		t.Fatalf("a permission from another connection returned %v", err)
	}
	if !allows(t, second, user, "posts.edit") || allows(t, second, user, "posts.view") {
		t.Fatal("operations on foreign values changed local grants or assignments")
	}
	if found := must(pbac.FindRoleIn(second, pbac.Global(), pbac.RoleKey(reader.ID))); found.ID != editor.ID {
		t.Fatalf("an explicit local key should resolve the local role, got %+v", found)
	}
}

func TestAssignmentWritesRejectAnIncompatibleHolderBeforeLookingUpRoles(t *testing.T) {
	t.Parallel()
	client := newApp(t)
	ctx := client.Context()
	editor := role(t, ctx, "editor")
	holder := &pbac.Target{Type: "user", Key: pbac.TextKey("01")}
	for _, write := range []func(context.Context, pbac.Place, *pbac.Target, ...pbac.RoleRef) error{
		pbac.AssignRoleIn[pbac.Target], pbac.RemoveRoleIn[pbac.Target], pbac.SyncRolesIn[pbac.Target],
	} {
		var invalid *pbac.InvalidMorphKeyError
		if err := write(ctx, pbac.Global(), holder, editor, pbac.Named("missing")); !errors.As(err, &invalid) {
			t.Fatalf("expected a holder key error before resolving roles, got %v", err)
		}
	}
	client.AssertDatabaseCount("pbac_assignment_locks", 0).AssertDatabaseCount("model_has_roles", 0)

	holder.Key = pbac.TextKey("9223372036854775807")
	check(t, pbac.AssignRoleIn(ctx, pbac.Global(), holder, editor))
	client.AssertDatabaseHas("model_has_roles", db.Values{"model_id": int64(9223372036854775807)})
}

func TestSyncLeavesRetainedAssignmentsInPlace(t *testing.T) {
	t.Parallel()
	ctx := newApp(t).Context()
	user := &User{ID: 1}
	kept, removed, added := role(t, ctx, "kept"), role(t, ctx, "removed"), role(t, ctx, "added")
	hold(t, ctx, user, kept, removed)
	must(db.Exec(ctx, `CREATE TRIGGER retain_assignment BEFORE DELETE ON model_has_roles WHEN OLD.role_id = `+kept.ID.String()+`
		BEGIN SELECT RAISE(ABORT, 'retained assignment should not be deleted'); END`))
	check(t, pbac.SyncRolesIn(ctx, pbac.Global(), user, kept, added))
	if got := roleNames(must(pbac.Roles(ctx, user))); len(got) != 2 || got[0] != "added" || got[1] != "kept" {
		t.Fatalf("expected added and kept assignments, got %v", got)
	}
}

func TestRoleLookupRequiresExactSpelling(t *testing.T) {
	t.Parallel()
	ctx := spatieApp(t, ignoringCase()).Context()
	stored := role(t, ctx, "Editor")
	var missing *pbac.RoleNotFoundError
	for _, ref := range []pbac.RoleRef{pbac.Named("editor"), pbac.RoleKey("0" + stored.ID.String())} {
		if _, err := pbac.FindRoleIn(ctx, pbac.Global(), ref); !errors.As(err, &missing) {
			t.Fatalf("an equivalent spelling should not find the role, got %v", err)
		}
	}
	if _, err := pbac.FindOrCreateRole(ctx, "editor"); !db.IsUniqueViolation(err) {
		t.Fatalf("a collision without an exact matching role should surface the unique violation, got %v", err)
	}
	if found := must(pbac.FindRoleIn(ctx, pbac.Global(), pbac.Named("Editor"))); found.ID != stored.ID {
		t.Fatalf("the exact name found %+v, want %+v", found, stored)
	}
}

func TestRoleCommandsRequireAnExactIdentifier(t *testing.T) {
	t.Parallel()
	client := newApp(t)
	ctx := client.Context()
	role(t, ctx, "editor")
	teamRole(t, ctx, 1, "editor")
	client.Command("pbac:role:assign --global 01 editor").
		AssertFailed().AssertErrorOutputContains("holder key")
	client.Command("pbac:role:assign --context-type=team --context-id=01 1 editor").
		AssertFailed().AssertErrorOutputContains("Role [editor] not found (team:01).")
	client.Command("pbac:role:assign --global 1 editor").AssertSuccessful()
	client.Command("pbac:role:revoke --global +1 editor").
		AssertFailed().AssertErrorOutputContains("holder key")
	client.AssertDatabaseCount("model_has_roles", 1)
}

func TestRoleAndPermissionDeletesRejectCoercedKeys(t *testing.T) {
	t.Parallel()
	ctx := newApp(t).Context()
	editor := role(t, ctx, "editor", "posts.edit")
	user := &User{ID: 1}
	hold(t, ctx, user, editor)
	for _, alias := range []string{"01", "+1", "1e0", "1.0", " 1"} {
		var missingRole *pbac.RoleNotFoundError
		if err := (pbac.Role{ID: pbac.TextKey(alias)}).Delete(ctx); !errors.As(err, &missingRole) {
			t.Errorf("deleting role key %q returned %v", alias, err)
		}
		var missingPermission *pbac.PermissionNotFoundError
		if err := (pbac.Permission{ID: pbac.TextKey(alias)}).Delete(ctx); !errors.As(err, &missingPermission) {
			t.Errorf("deleting permission key %q returned %v", alias, err)
		}
	}
	if !allows(t, ctx, user, "posts.edit") {
		t.Fatal("an equivalent spelling removed the canonical role or permission")
	}
}

func TestTargetCleanupRollsBackWithTheDeleteAndPreventsAccessOnKeyReuse(t *testing.T) {
	t.Parallel()
	client := newApp(t, withConfig(func(cfg *pbac.Config) {
		cfg.Tables.RoleHasPermissions, cfg.Columns.TargetMorphKey = "acl_grants", "record_key"
	}))
	ctx := client.Context()
	check(t, schema.Create(ctx, "cleanup_teams", func(table *schema.Blueprint) { table.ID() }))
	team := &cleanupTeam{ID: 7}
	check(t, db.Table("cleanup_teams").Insert(ctx, db.Values{"id": team.ID}))
	target, other := pbac.TargetOf(team), pbac.TargetOf(&Team{ID: team.ID})
	editor := role(t, ctx, "editor", "teams.list")
	check(t, editor.GivePermissionTo(ctx, "teams.edit", target))
	check(t, editor.GivePermissionTo(ctx, "teams.edit", other))
	user := &User{ID: 1}
	hold(t, ctx, user, editor)
	if !allows(t, ctx, user, "teams.edit", target) {
		t.Fatal("the target has a grant before cleanup")
	}

	rollback := errors.New("roll back the delete")
	err := db.Transaction(ctx, func(tx context.Context) error {
		if err := model.Delete(tx, team); err != nil {
			return err
		}
		if must(editor.HasPermissionTo(tx, "teams.edit", target)) {
			t.Fatal("the target still has its grant inside the transaction")
		}
		return rollback
	})
	if !errors.Is(err, rollback) || !must(editor.HasPermissionTo(ctx, "teams.edit", target)) {
		t.Fatalf("expected rollback to restore the grant, got %v", err)
	}

	check(t, model.Delete(ctx, team))
	check(t, db.Table("cleanup_teams").Insert(ctx, db.Values{"id": team.ID}))
	if allows(t, ctx, user, "teams.edit", target) {
		t.Fatal("the replacement record inherited a targeted grant")
	}
	if !allows(t, ctx, user, "teams.edit", other) || !must(editor.HasPermissionTo(ctx, "teams.list")) {
		t.Fatal("cleanup removed an unrelated grant")
	}
}

func TestCleanupSkipsIncompatibleMorphColumnsAndRemovesContextRoles(t *testing.T) {
	t.Parallel()
	ctx := newApp(t).Context()
	exact := &pbac.Target{Type: "team", Key: pbac.IntKey(1)}
	alias := &pbac.Target{Type: "team", Key: pbac.TextKey("01")}
	editor := role(t, ctx, "editor")
	check(t, editor.GivePermissionTo(ctx, "teams.edit", *exact))
	check(t, pbac.AssignRoleIn(ctx, pbac.Global(), exact, editor))
	must(pbac.FindOrCreateRoleIn(ctx, pbac.In(alias), "editor"))

	check(t, pbac.CleanupModel(ctx, alias))
	var missing *pbac.RoleNotFoundError
	if _, err := pbac.FindRoleIn(ctx, pbac.In(alias), pbac.Named("editor")); !errors.As(err, &missing) {
		t.Fatalf("cleanup left the role for the exact context identity, got %v", err)
	}
	if !must(editor.HasPermissionTo(ctx, "teams.edit", *exact)) || !must(pbac.HasRoleIn(ctx, pbac.Global(), exact, editor)) {
		t.Fatal("cleanup removed data for a different morph key")
	}
}
