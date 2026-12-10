<div align="center">

# 🛡️ laravel-go-pbac

**Policy-based access control for [Laravel for Go](https://laravel.com/go/docs).** Give users roles, scope permissions to teams or records, and see why a check allowed or denied access.

[![Go Reference](https://pkg.go.dev/badge/github.com/kirchDev/laravel-go-pbac.svg)](https://pkg.go.dev/github.com/kirchDev/laravel-go-pbac)
[![Release](https://img.shields.io/github/v/release/kirchDev/laravel-go-pbac?style=flat-square&color=4f46e5)](https://github.com/kirchDev/laravel-go-pbac/releases)
[![Tests](https://img.shields.io/github/actions/workflow/status/kirchDev/laravel-go-pbac/ci.yml?branch=main&style=flat-square&label=tests)](https://github.com/kirchDev/laravel-go-pbac/actions/workflows/ci.yml)

[Laravel edition](https://github.com/kirchDev/laravel-pbac) · [Laravel for Rust edition](https://github.com/kirchDev/laravel-rust-pbac)

</div>

## Installation

Requires Laravel for Go v0.3.0 and Go 1.27 or later.

```bash
go get github.com/kirchDev/laravel-go-pbac
```

Add `pbac.New()` to your application's `laravel.Options.Packages` and run `laravel migrate`. See the [installation guide](docs/1.getting-started/1.installation.md) for registration and schema settings.

## Quick start

With PBAC installed, run this in an application scope to grant a user the editor role and check the permission.

```go
func allowEditor(ctx context.Context, user *User) (bool, error) {
	editor, err := pbac.FindOrCreateRoleIn(ctx, pbac.Global(), "editor")
	if err != nil {
		return false, err
	}
	if err := editor.GivePermissionTo(ctx, "posts.update"); err != nil {
		return false, err
	}
	if err := pbac.AssignRoleIn(ctx, pbac.Global(), user, editor); err != nil {
		return false, err
	}
	return pbac.Allows(ctx, user, "posts.update")
}
```

The [first-check guide](docs/1.getting-started/2.first-check.md) shows how to narrow that grant to a single post.

## Features

- Global and contextual roles, including roles inherited through teams.
- Permission grants for all records or a single target, with optional conditions.
- Access policies that can allow or deny an ability before role checks.
- Request-scoped caching, decision traces and a configurable schema shared with laravel-pbac.

## Documentation

| I want to… | Read |
| --- | --- |
| Understand access checks | [How a check is decided](docs/2.concepts/1.how-a-check-is-decided.md) |
| Use roles per organisation or team | [Roles and contexts](docs/2.concepts/2.roles-and-contexts.md) · [Organisations, teams and repositories](docs/3.guides/01.organisations-teams-and-repositories.md) |
| Scope grants and inherit roles | [Permissions and targets](docs/2.concepts/3.permissions-and-targets.md) · [Conditions](docs/3.guides/02.limit-a-permission-with-a-condition.md) · [Team inheritance](docs/3.guides/04.inherit-roles-through-a-team.md) |
| Set policy rules | [Deny or allow with policies](docs/3.guides/03.deny-or-allow-with-policies.md) · [Authorize in Laravel policies](docs/3.guides/10.authorize-in-policies.md) |
| Debug and test authorization | [Caching and changes](docs/2.concepts/4.caching-and-changes.md) · [Decision traces](docs/3.guides/05.find-out-why-access-was-decided.md) · [Decision reasons](docs/4.reference/3.decision-reasons.md) · [Testing](docs/3.guides/06.test-your-access-rules.md) |
| Manage access data | [Console commands](docs/4.reference/2.console-commands.md) · [Delete users, teams and organisations](docs/3.guides/07.delete-users-teams-and-organisations.md) · [Database schema and configuration](docs/4.reference/1.database-schema.md) |
| Upgrade or migrate | [Upgrade from 0.1](docs/3.guides/08.upgrade-from-0-1.md) · [Migrate from Spatie](docs/3.guides/09.migrate-from-spatie-laravel-permission.md) · [Share a database with Laravel](docs/3.guides/11.share-a-database-with-laravel-pbac.md) |

See [pkg.go.dev](https://pkg.go.dev/github.com/kirchDev/laravel-go-pbac) for the Go API.

## Contributing

Target `dev` and use Conventional Commits. See [CONTRIBUTING.md](CONTRIBUTING.md) for setup and checks.

## Versioning

Versions follow [Semantic Versioning](https://semver.org/). While Laravel for Go is pre-1.0, a new minor of this module may require a breaking framework upgrade. See the [release notes](https://github.com/kirchDev/laravel-go-pbac/releases).

## License

[MIT](LICENSE) © [Titus Kirch](https://github.com/TitusKirch/) / [IT-Dienstleistungen Titus Kirch](https://kirch.dev)
