<div align="center">

# 🛡️ laravel-go-pbac

**Policy-based access control for [Laravel for Go](https://laravel.com/go/docs) — roles, permissions, multi-tenant scoping and decision tracing, on the same schema as [laravel-pbac](https://github.com/kirchDev/laravel-pbac).**

[![Go Reference](https://pkg.go.dev/badge/github.com/kirchDev/laravel-go-pbac.svg)](https://pkg.go.dev/github.com/kirchDev/laravel-go-pbac)
[![Release](https://img.shields.io/github/v/release/kirchDev/laravel-go-pbac?style=flat-square&color=4f46e5)](https://github.com/kirchDev/laravel-go-pbac/releases)
[![Tests](https://img.shields.io/github/actions/workflow/status/kirchDev/laravel-go-pbac/ci.yml?branch=main&style=flat-square&label=tests)](https://github.com/kirchDev/laravel-go-pbac/actions/workflows/ci.yml)
[![Go](https://img.shields.io/github/go-mod/go-version/kirchDev/laravel-go-pbac?style=flat-square&color=00add8)](go.mod)
[![License: MIT](https://img.shields.io/github/license/kirchDev/laravel-go-pbac?style=flat-square&color=10b981)](LICENSE)

**Looking for Laravel or Laravel for Rust?** → [laravel-pbac](https://github.com/kirchDev/laravel-pbac) · [laravel-rust-pbac](https://github.com/kirchDev/laravel-rust-pbac)

</div>

---

```go
pbac.Allows(pbac.WithOrganisation(ctx, org.ID), &user, "members.invite") // ✅ true, nil
```

That's it. Tenant-aware authorization in one call, answered from a per-request cache, with a trace of why.

## 📦 Installation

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
err = pbac.AssignRole(ctx, &user, editor)

pbac.Allows(ctx, &user, "posts.update")                       // ✅ true — every post
pbac.Allows(ctx, &user, "posts.update", pbac.TargetOf(&post)) // ✅ true
pbac.Inspect(ctx, &user, "posts.update")                      // ✅ *Decision with a trace
```

A grant can also target a single model: `role.GivePermissionTo(ctx, "posts.delete", pbac.TargetOf(&post))`.

## ✨ Features

- **🎭 Roles & permissions** — grants for every model or for one target model, integer / UUID / ULID keys.
- **🏢 Organisation/tenant scoping** — carried by the `context.Context`, so a scope ends with the context it lives in and never leaks into another request.
- **🚪 Policy integration** — `pbac.Ability` and `pbac.AbilityOr` return an `auth.Ability`, ready for your `policies` package.
- **⚡ Per-request cache** — repeated checks in one request or job are free; every write through the package forgets it.
- **🔍 Decision trace** — the steps behind every decision, redacted in production; optional structured logging through `log/slog`.
- **🧰 Configurable schema** — table names, column names and key types, read when the migrations run.
- **🔁 Shared database with laravel-pbac** — same tables, same migration names: a PHP and a Go application can authorize against one database.

## 🚪 Authorizing in policies

Laravel for Go has no global gate, so a policy asks PBAC and keeps its own rule for abilities PBAC doesn't manage:

```go
func UpdatePost(ctx context.Context, post *models.Post) auth.Ability[models.User] {
	return pbac.AbilityOr(ctx, "posts.update", func(user *models.User) error {
		return auth.Allow(user.ID == post.UserID) // until posts.update exists
	}, pbac.TargetOf(post))
}

if err := auth.Authorize(r, policies.UpdatePost(r, &post)); err != nil {
	return web.Fail(err) // 403 with the reason code
}
```

`pbac.Inspect` returns `nil` for an ability no permission row names, so your own rule keeps deciding until you create one. `PBAC_MANAGE_EXISTING_PERMISSIONS_ONLY=false` denies those instead, and `PBAC_FALLBACK_TO_POLICIES=false` ignores the fallback. The [guide](docs/1.guides/1.authorize-in-policies.md) covers rolling it out.

## 🏢 Multi-tenant authorization

Enable organisation scoping (`PBAC_ORGANISATION_ENABLED=true`), then scope the checks:

```go
admin, _ := pbac.FindOrCreateOrganisationRole(ctx, org.ID, "admin") // organisation-bound
support, _ := pbac.FindOrCreateRole(ctx, "support")                 // global

inOrg := pbac.WithOrganisation(ctx, org.ID)
pbac.Allows(inOrg, &user, "members.invite")                          // org roles + global roles
pbac.Allows(pbac.WithoutOrganisation(ctx), &user, "admin.impersonate") // global roles only
```

The organisation is part of the cache key, so a decision made in one organisation is never reused in another. To take the organisation from the request instead of passing it around, set `Config.ResolveOrganisation`, for example to read the tenant your middleware stored in the context.

`pbac.SyncRoles(inOrg, &user, admin)` replaces the user's roles in the active organisation. Global roles and roles in other organisations keep their existing assignments, even when passed explicitly. Calling `pbac.SyncRoles(inOrg, &user)` clears just that organisation's roles. With organisations disabled or no organisation active, a sync replaces all of the user's roles.

<details>
<summary>Resolving roles by name never crosses scopes</summary>

`pbac.Named("owner")` looks in the active organisation only and fails with a `*NoActiveOrganisationError` outside `WithOrganisation` while organisations are enabled — a forgotten scope must not silently pick a global role of the same name. `pbac.Global("superadmin")` finds a global role explicitly, and `pbac.RoleKey(id)` finds one by its primary key.

</details>

## 🧰 Console commands

Bootstrapping the first administrator is a data operation, not a migration:

```bash
# Grant a global role to the user with key 1
laravel pbac:role:assign --global 1 superadmin

# Grant an organisation-bound role to a model of another morph type
laravel pbac:role:assign --organisation=42 --type=member 0190c3e2-… owner

# Take it away again
laravel pbac:role:revoke --global 1 superadmin
```

<details>
<summary>All command options</summary>

| Option           | What it does                                                                                     |
| :--------------- | :----------------------------------------------------------------------------------------------- |
| `--global`       | Target the global role. Required while organisations are enabled and the role isn't bound to one. |
| `--organisation` | Target the role bound to this organisation. Mutually exclusive with `--global`.                   |
| `--type`         | Morph type of the model that holds the role. Defaults to `PBAC_DEFAULT_MORPH` (`user`).            |

</details>

> [!IMPORTANT]
> **Scope is never inferred.** While organisations are enabled, exactly one of `--global` / `--organisation=` is required. With them off, neither flag applies.

Both commands print the model's resulting roles, which is the verification a bootstrap call needs. Moving over from spatie/laravel-permission? `PBAC_ENABLE_SPATIE_MIGRATION_COMMAND=true` registers `pbac:migrate-from-spatie` — see the [guide](docs/1.guides/3.migrate-from-spatie-laravel-permission.md).

## 🔍 Decision trace

Every decision carries its reason code and the steps that led to it:

```go
decision, err := pbac.Inspect(ctx, &user, "posts.update")

decision.Reason()              // "pbac.role_permission_allowed" | "pbac.no_matching_role_permission" | …
decision.Trace().Formatted()   // "role_permission_query(allowed=true, targeted=false) → role_permission_allowed"
pbac.LastDecision(ctx)         // the latest decision of this request
```

Production redacts the trace context unless `APP_DEBUG` is on (step names stay). `PBAC_TRACE_REDACT=true|false` forces it either way, and `pbac.WithUnredactedTrace(ctx)` lifts it for one debugging scope.

<details>
<summary>Structured logging of decisions</summary>

`PBAC_TRACE_LOG=true` writes each fresh decision as a `pbac.decision` record to the default `slog` logger, at `PBAC_TRACE_LOG_LEVEL` (`info`). `PBAC_TRACE_LOG_ON=deny` (the default) logs denials only, `all` logs every decision.

</details>

## ⚡ The per-request cache

Each request, job and command gets its own cache for decisions and permission lookups — nothing to install. Every write through the package — roles, permissions, grants, assignments — forgets it. A write that bypasses the package calls `pbac.ForgetCached(ctx)`.

## 🔁 Sharing a database with laravel-pbac

The migrations carry the same names, tables, columns and indexes as [laravel-pbac](https://github.com/kirchDev/laravel-pbac)'s for the same settings, so either application can migrate first. The one thing to align is the morph type: Laravel for Go stores `user`, Laravel stores `App\Models\User` unless a morph map says otherwise. The [guide](docs/1.guides/2.share-a-database-with-laravel-pbac.md) walks through it.

## 🚨 Errors and startup checks

The package's errors carry an HTTP status (`StatusCode()`): a role or permission that isn't found answers **404**, a role looked up by name outside `WithOrganisation` while organisations are enabled answers **500** — that one is a bug in the calling code. Map either differently in your application's `Errors`.

`Register` checks the table and column names, key types and logging settings when the application starts, so a setting the migrations or queries couldn't use stops the deploy instead of failing the first request.

## 🧹 Cascade behaviour on delete

| When you delete…               | These rows go away automatically                                            |
| :----------------------------- | :-------------------------------------------------------------------------- |
| A role                         | All `role_has_permissions` rows for that role + all `model_has_roles` rows. |
| A permission                   | All `role_has_permissions` rows referencing it.                             |
| A host model (e.g. a user) row | **Not** automatic. `model_has_roles` rows on the morph side are orphaned.   |

The host-model side is polymorphic (`model_type` + `model_id`), so no foreign key enforces it. Remove all of a model's roles with `pbac.SyncRoles(pbac.WithoutOrganisation(ctx), &user)` when you delete it, or prune them periodically.

## ⚙️ Configuration

| Setting                          | Env                                     | What it controls                                                     |
| :------------------------------- | :-------------------------------------- | :------------------------------------------------------------------- |
| `OrganisationEnabled`            | `PBAC_ORGANISATION_ENABLED`             | Organisation-bound roles. Default `false`.                           |
| `ManageExistingPermissionsOnly`  | `PBAC_MANAGE_EXISTING_PERMISSIONS_ONLY` | Leave abilities without a permission row undecided. Default `true`.  |
| `FallbackToPolicies`             | `PBAC_FALLBACK_TO_POLICIES`             | Let `AbilityOr` fall back for unmanaged abilities. Default `true`.   |
| `RedactTraces`                   | `PBAC_TRACE_REDACT`                     | Force trace redaction on or off. Default: redact in production.      |
| `LogDecisions` / `LogOn`         | `PBAC_TRACE_LOG` / `PBAC_TRACE_LOG_ON`  | Log decisions to `slog`. Default off / `deny`.                       |
| `LogLevel`                       | `PBAC_TRACE_LOG_LEVEL`                  | Level of the decision records. Default `info`.                       |
| `DefaultMorph`                   | `PBAC_DEFAULT_MORPH`                    | Morph type the console commands assume. Default `user`.              |
| `SpatieMigrationCommand`         | `PBAC_ENABLE_SPATIE_MIGRATION_COMMAND`  | Register `pbac:migrate-from-spatie`. Default `false`.                |
| `ResolveOrganisation`            | —                                       | The organisation of a context without `WithOrganisation`.            |
| `Tables.*` / `Columns.*`         | —                                       | Table and column names. Set **before** migrating.                    |
| `Keys.*`                         | —                                       | `KeyID` / `KeyUUID` / `KeyULID` per key kind. Set **before** migrating. |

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
- **The organisation lives in the context.** `WithOrganisation` returns a new context instead of setting state on a resolver, so there is nothing to reset between requests and no Octane listener.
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
