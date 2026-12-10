<div align="center">

# 🛡️ laravel-go-pbac

**Policy-based access control for [Laravel for Go](https://laravel.com/go/docs) — roles, permissions, roles of a team, project or tenant, and decision tracing, on the same schema as [laravel-pbac](https://github.com/kirchDev/laravel-pbac).**

[![Go Reference](https://pkg.go.dev/badge/github.com/kirchDev/laravel-go-pbac.svg)](https://pkg.go.dev/github.com/kirchDev/laravel-go-pbac)
[![Release](https://img.shields.io/github/v/release/kirchDev/laravel-go-pbac?style=flat-square&color=4f46e5)](https://github.com/kirchDev/laravel-go-pbac/releases)
[![Tests](https://img.shields.io/github/actions/workflow/status/kirchDev/laravel-go-pbac/ci.yml?branch=main&style=flat-square&label=tests)](https://github.com/kirchDev/laravel-go-pbac/actions/workflows/ci.yml)
[![Go](https://img.shields.io/github/go-mod/go-version/kirchDev/laravel-go-pbac?style=flat-square&color=00add8)](go.mod)
[![License: MIT](https://img.shields.io/github/license/kirchDev/laravel-go-pbac?style=flat-square&color=10b981)](LICENSE)

**Looking for Laravel or Laravel for Rust?** → [laravel-pbac](https://github.com/kirchDev/laravel-pbac) · [laravel-rust-pbac](https://github.com/kirchDev/laravel-rust-pbac)

</div>

---

```go
inTeam, err := pbac.WithContexts(ctx, &team)
pbac.Allows(inTeam, &user, "members.invite") // ✅ true, nil
```

That's it. Authorization inside a team, a project or a tenant in one call, with per-request caching and a decision trace.

## 📦 Installation

Requires Laravel for Go (`go.laravel.com`) v0.3.0. Earlier betas are unsupported.

```bash
go get github.com/kirchDev/laravel-go-pbac
```

List the package in `bootstrap/app.go`. It brings its settings, the migrations, two console commands and the `pbac.From(ctx)` service:

```go
import (
	pbac "github.com/kirchDev/laravel-go-pbac"
	laravel "go.laravel.com"
)

func Options() laravel.Options {
	return laravel.Options{
		Packages: []laravel.Package{pbac.New()},
		// ...
	}
}
```

The migrations run with your own on the next `laravel migrate`, and `laraveltest.RefreshDatabase` builds them into your test database.

> [!IMPORTANT]
> Set table names, column names and key types (`Config.Tables`, `Columns`, `Keys`) **before** you migrate — the migrations bake them into the schema.

## 🚀 Quick start

Any model can hold roles — the package reads its morph type and primary key, no embedding or interface required:

```go
editor, err := pbac.FindOrCreateRole(ctx, "editor")
err = editor.GivePermissionTo(ctx, "posts.update")
err = pbac.AssignRoleIn(ctx, pbac.Global(), &user, editor)

pbac.Allows(ctx, &user, "posts.update")                       // ✅ true — every post
pbac.Allows(ctx, &user, "posts.update", pbac.TargetOf(&post)) // ✅ true
pbac.Inspect(ctx, &user, "posts.update")                      // ✅ *Decision with a trace
```

A grant can also target a single model: `role.GivePermissionTo(ctx, "posts.delete", pbac.TargetOf(&post))`.

Register a named `pbac.Condition` in `pbac.Config.Conditions` at startup, then grant it with `role.GivePermissionToWhen(ctx, "posts.update", "owns-post")`. Check with `pbac.TargetOf(&post)` so the callback receives the original record. Revoke a grant before changing its condition. `pbac.PermissionNames` lists only abilities granted unconditionally for every model.

## ✨ Features

- **🎭 Roles & permissions** — grants for every model or for one target model, integer / UUID / ULID keys.
- **🏢 Contexts** — a role is global or belongs to one team, project, tenant or other model. The active ones are carried by the `context.Context`, so they end with it and never leak into another request.
- **🚪 Policy integration** — `pbac.Ability` and `pbac.AbilityOr` return an `auth.Ability`, ready for your `policies` package.
- **⚡ Per-request cache** — repeated checks can reuse decisions within a request or job. Writes through the package clear the cache.
- **🔍 Decision trace** — the steps behind every decision, redacted in production; optional structured logging through `log/slog`.
- **🧰 Configurable schema** — table names, column names and key types, read when the migrations run.
- **🔁 Shared database with laravel-pbac** — same tables, same migration names: a PHP and a Go application can authorize against one database.

## 🚪 Authorizing in policies

Laravel for Go has no global gate, so a policy asks PBAC and keeps its own rule for abilities PBAC doesn't manage:

```go
func UpdatePost(post *models.Post) auth.Ability[models.User] {
	return pbac.AbilityOr("posts.update", func(_ context.Context, user *models.User) error {
		return auth.Allow(user.ID == post.UserID) // until posts.update exists
	}, pbac.TargetOf(post))
}

if err := auth.Authorize(r, policies.UpdatePost(&post)); err != nil {
	return web.Fail(err) // 403 with the reason code
}
```

Laravel passes the request context to the ability when it runs. PBAC and the fallback use that context.

`pbac.Inspect` returns `nil` for an ability no permission row names, so your own rule keeps deciding until you create one. `PBAC_MANAGE_EXISTING_PERMISSIONS_ONLY=false` denies those instead, and `PBAC_FALLBACK_TO_POLICIES=false` ignores the fallback. The [guide](docs/1.guides/1.authorize-in-policies.md) covers rolling it out.

## 🏢 Roles of a team, a project or a tenant

A role is either global or belongs to exactly one **context**: any model, such as a team, a project or a tenant. A check counts the actor's global roles and its roles in the contexts that are active:

```go
support, _ := pbac.FindOrCreateRole(ctx, "support")               // global
admin, _ := pbac.FindOrCreateRoleIn(ctx, pbac.In(&team), "admin") // a role of this team
err := pbac.AssignRoleIn(ctx, pbac.In(&team), &user, admin)

inTeam, err := pbac.WithContexts(ctx, &team)
pbac.Allows(inTeam, &user, "members.invite") // the team's roles + global roles
pbac.Allows(ctx, &user, "admin.impersonate") // global roles only
```

`WithContexts` takes one or more contexts — `pbac.WithContexts(ctx, &team, &project)` — and replaces the ones that were active. Their order doesn't matter, and the same context given twice counts once. The set of active contexts is part of the cache key, so a decision made in one team is never reused in another.

A record can name the contexts it belongs to. Then only the active contexts it names count for a check against it, so a role of one team grants nothing on another team's record:

```go
func (p Post) PBACContexts() []any { return []any{&pbac.Target{Type: "team", Key: pbac.IntKey(p.TeamID)}} }

pbac.Allows(inTeam, &user, "posts.update", pbac.TargetOf(&post))               // the record's own declaration
pbac.Allows(inTeam, &user, "posts.update", pbac.TargetOf(&post).Within(&team)) // named for this check
```

<details>
<summary>Assigning, removing and syncing work in exactly one place</summary>

`AssignRole`, `RemoveRole`, `SyncRoles`, `HasRole` and `FindRole` work in the one active context. With no active context, or several, a change returns a `*PlaceRequiredError` before anything is written and `HasRole` reports `false` — nothing falls back to the global roles. `AssignRoleIn`, `RemoveRoleIn`, `SyncRolesIn`, `HasRoleIn` and `FindRoleIn` name the place instead: `pbac.Global()` or `pbac.In(&team)`.

A role is looked up in that place only, whether you pass the `Role`, `pbac.Named("owner")` or `pbac.RoleKey(id)`: a role of another place is not found, and the model's roles stay as they were. `pbac.SyncRolesIn(ctx, pbac.In(&team), &user, admin)` replaces the user's roles of that team and leaves the global roles and the roles of other contexts alone; without roles it clears just that team's.

</details>

### Inheriting roles through a team

When a team holds a role in a project, anyone directly assigned a role of the team can inherit it. Register the team model in `laravel.Options.Morphs` so PBAC can check that the team's row exists and its `deleted_at` column, if present, is null.

```go
lead, err := pbac.FindOrCreateRoleIn(ctx, pbac.In(&team), "lead")
editor, err := pbac.FindOrCreateRoleIn(ctx, pbac.In(&project), "editor")
err = pbac.AssignRoleIn(ctx, pbac.In(&team), &user, lead)
err = pbac.AssignRoleIn(ctx, pbac.In(&project), &team, pbac.OnlyForRole(editor, lead))

inProject, err := pbac.WithContexts(ctx, &project)
pbac.HasRole(inProject, &user, editor) // true
```

In this example the project alone is active. Only leads inherit the editor role, which the team holds directly. Global roles stay with their holders, and inheritance follows a single direct membership. `HasRole`, `PermissionNames` and authorization include inherited roles. `Roles` and the console commands list the holder's direct roles.

An unrestricted assignment and several assignments with different limits can coexist. Pass `OnlyForRole` to revoke one restricted assignment. Revoking the role by itself removes every assignment for that role. Sync replaces all assignments in the selected place, including the restricted ones.

## 🧰 Console commands

Bootstrapping the first administrator is a data operation, not a migration:

```bash
# Grant a global role to the user with key 1
laravel pbac:role:assign --global 1 superadmin

# Grant a role of team 42 to a model of another morph type
laravel pbac:role:assign --context-type=team --context-id=42 --type=member 0190c3e2-… owner

# Take it away again
laravel pbac:role:revoke --global 1 superadmin

# Assign the editor role of project 42 to team 7, with inheritance for its leads
laravel pbac:role:assign --context-type=project --context-id=42 --type=team --only-for-role=lead 7 editor
```

<details>
<summary>All command options</summary>

| Option            | What it does                                                                           |
| :---------------- | :------------------------------------------------------------------------------------- |
| `--global`        | Use the global role.                                                                   |
| `--context-type`  | Morph type of the context the role belongs to. Needs `--context-id`.                    |
| `--context-id`    | Key of that context. Needs `--context-type`.                                            |
| `--type`          | Morph type of the model that holds the role. Defaults to `PBAC_DEFAULT_MORPH` (`user`). |
| `--only-for-role` | Name of a role in the holder's own context that limits who can inherit the assignment. |

</details>

> [!IMPORTANT]
> **The place is never inferred.** Pass `--global`, or both `--context-type` and `--context-id` — never both kinds, never neither.

Both commands print the model's resulting roles, which is the verification a bootstrap call needs. Moving over from spatie/laravel-permission? `PBAC_ENABLE_SPATIE_MIGRATION_COMMAND=true` registers `pbac:migrate-from-spatie` — see the [guide](docs/1.guides/3.migrate-from-spatie-laravel-permission.md).

## 🔍 Decision trace

Every decision carries its reason code and the steps that led to it:

```go
decision, err := pbac.Inspect(ctx, &user, "posts.update")

decision.Reason()              // "pbac.role_permission_allowed" | "pbac.no_matching_role_permission" | …
decision.Trace().Formatted()   // "role_permission_grant(role_id=1, role=editor, …) → role_permission_query(…) → role_permission_allowed"
pbac.LastDecision(ctx)         // the latest decision of this request
```

An allowed decision names the granting role, its context and the morph type and key of the holder it came through. Production redacts the trace context unless `APP_DEBUG` is on (step names stay). `PBAC_TRACE_REDACT=true|false` forces it either way, and `pbac.WithUnredactedTrace(ctx)` lifts it for one debugging scope.

<details>
<summary>Structured logging of decisions</summary>

`PBAC_TRACE_LOG=true` writes each fresh decision as a `pbac.decision` record to the default `slog` logger, at `PBAC_TRACE_LOG_LEVEL` (`info`). `PBAC_TRACE_LOG_ON=deny` (the default) logs denials only, `all` logs every decision.

</details>

## ⚡ The per-request cache

Each request, job and command gets its own cache for decisions and permission lookups — nothing to install. Every write through the package — roles, permissions, grants, assignments — forgets it. A write that bypasses the package calls `pbac.ForgetCached(ctx)`. Checks with a conditional candidate evaluate it afresh, and checks that depend on inheritance verify the holder on each call. Inside a database transaction nothing is remembered and nothing is answered from memory, so a check never outlives a rollback.

## 🔁 Sharing a database with laravel-pbac

The migrations carry the same names, tables, columns and indexes as [laravel-pbac](https://github.com/kirchDev/laravel-pbac)'s for the same settings, so either application can migrate first. The one thing to align is the morph type: Laravel for Go stores `user`, Laravel stores `App\Models\User` unless a morph map says otherwise. The [guide](docs/1.guides/2.share-a-database-with-laravel-pbac.md) walks through it and names the versions that fit together.

## 🚨 Errors and startup checks

The package's errors carry an HTTP status (`StatusCode()`): a role or permission that isn't found answers **404**; a role change without exactly one place (`*PlaceRequiredError`) and a context that can't be used (`*InvalidContextError`) answer **500** — those are bugs in the calling code. Map either differently in your application's `Errors`.

`Register` checks the table and column names, key types, condition registry and logging settings when the application starts, so an unusable setting stops the deploy before the first request.

## 🧹 Cascade behaviour on delete

| When you delete…            | These rows go away                                                    |
| :-------------------------- | :-------------------------------------------------------------------- |
| A role                      | Its grants, its assignments and any assignments limited to the role.  |
| A permission                | Its role grants and policy links.                                     |
| A model with a cleanup hook | Its assignments, lock, context roles and context policies.            |

Call cleanup in the Laravel for Go `Deleting` hook of each model that holds roles or owns access data as a context.

```go
func (team *Team) Deleting(ctx context.Context) error {
    return pbac.CleanupModel(ctx, team)
}
```

`model.Delete` runs the hook in the same transaction as the row deletion. Soft-deleting by setting `deleted_at` retains the model's access data. For a `db.Table` delete or raw SQL, call `pbac.CleanupModel` in the same transaction as the delete. You can pass a `*pbac.Target` when you only have the morph type and key. Complete cleanup before reusing the key.

## ⚙️ Configuration

| Setting                          | Env                                     | What it controls                                                     |
| :------------------------------- | :-------------------------------------- | :------------------------------------------------------------------- |
| `ManageExistingPermissionsOnly`  | `PBAC_MANAGE_EXISTING_PERMISSIONS_ONLY` | Leave abilities without a permission row undecided. Default `true`.  |
| `FallbackToPolicies`             | `PBAC_FALLBACK_TO_POLICIES`             | Let `AbilityOr` fall back for unmanaged abilities. Default `true`.   |
| `RedactTraces`                   | `PBAC_TRACE_REDACT`                     | Force trace redaction on or off. Default: redact in production.      |
| `LogDecisions` / `LogOn`         | `PBAC_TRACE_LOG` / `PBAC_TRACE_LOG_ON`  | Log decisions to `slog`. Default off / `deny`.                       |
| `LogLevel`                       | `PBAC_TRACE_LOG_LEVEL`                  | Level of the decision records. Default `info`.                       |
| `DefaultMorph`                   | `PBAC_DEFAULT_MORPH`                    | Morph type the console commands assume. Default `user`.              |
| `SpatieMigrationCommand`         | `PBAC_ENABLE_SPATIE_MIGRATION_COMMAND`  | Register `pbac:migrate-from-spatie`. Default `false`.                |
| `Tables.*` / `Columns.*`         | —                                       | Table and column names. Set **before** migrating.                    |
| `Keys.*`                         | —                                       | `KeyID` / `KeyUUID` / `KeyULID` per key kind. Set **before** migrating. |
| `Upgrade.*`                      | —                                       | What the migrations need to convert roles of organisations: the morph type they become roles of, and the old column's name. |

Change any of them in code; the functions run after the environment is read:

```go
pbac.New(func(cfg *pbac.Config) {
	cfg.Keys.ModelMorph = pbac.KeyUUID
	cfg.Tables.Roles = "acl_roles"
})
```

<details>
<summary>What differs from laravel-pbac</summary>

- **No gate hook.** Laravel for Go checks abilities through policy functions, so there is no `gate.enabled` / `before_hook_enabled`; policies call `pbac.Ability` or `pbac.AbilityOr`. `fallback_to_laravel_gates` is `FallbackToPolicies`.
- **The active contexts live in the `context.Context`.** `WithContexts` returns a new context instead of setting state on a resolver, so there is nothing to reset between requests and no Octane listener.
- **Migrations are registered, not published.** They run with the application's own; the names stay the shared ones.
- **Console flags.** The commands take the model's key and `--type=<morph>` instead of `--model` / `--column`, and don't look the model up first.
- **Logging** goes to the default `slog` logger instead of a log channel, and the cache is per unit of work only (no `cache.*` store settings).

</details>

## 🤝 Contributing

PRs welcome — branch off and target `dev`. Conventional Commits required (enforced via commitlint); husky lints and formats on `git commit`. `go test ./...` runs the suite on in-memory SQLite, each test on its own `laraveltest` application — no host app required. Setup and the full set of checks: [CONTRIBUTING.md](CONTRIBUTING.md).

> [!TIP]
> Run `pnpm check:fix` (meta tooling) and `gofmt -s -w .` before pushing — CI will catch what husky missed.

## 🛣️ Versioning

[Semantic Versioning](https://semver.org/) via [release-please](https://github.com/googleapis/release-please) — see [CHANGELOG.md](CHANGELOG.md). Laravel for Go is pre-1.0 as well, so a minor release of this module may follow a breaking go.laravel.com minor.

## 📄 License

[MIT](LICENSE) © [Titus Kirch](https://github.com/TitusKirch/) / [IT-Dienstleistungen Titus Kirch](https://kirch.dev)
