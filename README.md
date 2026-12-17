<div align="center">

<picture>
  <source media="(prefers-color-scheme: dark)" srcset="https://raw.githubusercontent.com/kirchDev/laravel-pbac/v0.13.0/docs/_assets/brand/mark-dark.svg">
  <img src="https://raw.githubusercontent.com/kirchDev/laravel-pbac/v0.13.0/docs/_assets/brand/mark.svg" alt="" width="64">
</picture>

# laravel-go-pbac

**Policy-based access control for [Laravel for Go](https://laravel.com/go/docs)** — roles, permissions scoped to teams or records, and decision traces that say why.

[![Go Reference](https://pkg.go.dev/badge/github.com/kirchDev/laravel-go-pbac.svg)](https://pkg.go.dev/github.com/kirchDev/laravel-go-pbac)
[![Release](https://img.shields.io/github/v/release/kirchDev/laravel-go-pbac?style=flat-square&color=4f46e5)](https://github.com/kirchDev/laravel-go-pbac/releases)
[![Tests](https://img.shields.io/github/actions/workflow/status/kirchDev/laravel-go-pbac/ci.yml?branch=main&style=flat-square&label=tests)](https://github.com/kirchDev/laravel-go-pbac/actions/workflows/ci.yml)

**[📚 Documentation](https://laravel-pbac.duxt.page/go)**

Also for [Laravel](https://github.com/kirchDev/laravel-pbac) and [Laravel for Rust](https://github.com/kirchDev/laravel-rust-pbac)

</div>

---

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

That's it. A role, a permission and a check, in the same database a Laravel app can share.

## 📦 Install & run

Requires Laravel for Go v0.3.0 and Go 1.27 or later.

```bash
go get github.com/kirchDev/laravel-go-pbac
```

Add `pbac.New()` to `laravel.Options.Packages` and run `laravel migrate`. The [installation guide](https://laravel-pbac.duxt.page/go/getting-started/installation) covers registration and schema settings. Run the [first authorization test](https://laravel-pbac.duxt.page/go/getting-started/first-run). The Go API is on [pkg.go.dev](https://pkg.go.dev/github.com/kirchDev/laravel-go-pbac).

## 🤝 Contributing

Target `dev` and use Conventional Commits; setup and checks are in [CONTRIBUTING.md](CONTRIBUTING.md).

## Branding

The Go edition uses the shared PBAC shield. The [branding guide](https://laravel-pbac.duxt.page/php/contributing/branding) covers the placeholder artwork, font and source assets.

## 🛣️ Versioning

Releases follow [Semantic Versioning](https://semver.org/) and are prepared with bumpthis. See the [release notes](https://github.com/kirchDev/laravel-go-pbac/releases). While Laravel for Go is pre-1.0, a new minor of this module may require a breaking framework upgrade.

## 📄 License

[MIT](LICENSE) © [Titus Kirch](https://github.com/TitusKirch/) / [IT-Dienstleistungen Titus Kirch](https://kirch.dev)
