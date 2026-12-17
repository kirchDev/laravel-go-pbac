# Contributing to laravel-go-pbac

This page is the short version. How the code is laid out, how the website is built and how a release is made are in the [contributing docs](https://laravel-pbac.duxt.page/go/contributing/development).

## Code of Conduct

This project follows the [Contributor Covenant Code of Conduct](CODE_OF_CONDUCT.md). By participating, you agree to uphold it.

## Reporting issues

- **Bugs**: a [Bug report](https://github.com/kirchDev/laravel-go-pbac/issues/new?template=bug_report.yml), ideally with a failing test.
- **Features**: a [Feature request](https://github.com/kirchDev/laravel-go-pbac/issues/new?template=feature_request.yml).
- **Questions, ideas, maybe-bugs**: the [Discord forum](https://discord.kirch.dev/).
- **Security vulnerabilities**: never a public issue — see [SECURITY.md](SECURITY.md).

## Development setup

Go 1.27+ (the `go` line in `go.mod`), Node 24+ and pnpm 12 — pinned in `go.mod`, `.nvmrc` and `package.json`. [golangci-lint](https://golangci-lint.run/) v2 runs the lints.

```bash
git clone https://github.com/kirchDev/laravel-go-pbac.git
cd laravel-go-pbac
pnpm install   # wires the husky hooks
go test ./...
```

## Running the suite

The gate is `verify` in [`.tituskirch-skills.json`](.tituskirch-skills.json). Run it before you push:

```bash
pnpm check && test -z "$(gofmt -s -l .)" && go vet ./... && golangci-lint run && go test ./...
```

It is made of `go test ./...`, `gofmt -s -l .` (must print nothing), `go vet ./...`, `golangci-lint run` and `pnpm check` (`check:fix`). CI runs the same; keep them green.

## Branching & PRs

1. Branch off `dev` and target `dev`. Promotion and release PRs target `main`.
2. Sign commits and use Conventional Commits. If signing fails, stop and report it. Mark breaking changes with `feat!:` or a `BREAKING CHANGE:` footer.
3. One concern per PR.
4. Code changes need tests: a regression test for a fix, the happy path plus an edge case for a feature.
5. Changing a default means updating the README, the `Config` docs and, where it applies, the migration.

## Style & quality gates

Husky runs lint-staged on every commit — don't `--no-verify` unless the maintainer asks.

Every `Partly` cell on a comparison page needs a short hover note that explains what is missing or when the feature works. Check the project's documentation or code for each rating. See the [comparison page rules](https://laravel-pbac.duxt.page/go/contributing/website#comparison-pages).

## Releases

Promote `dev` to `main` with a merge commit. The Release workflow uses bumpthis to prepare a signed release PR. Merge that PR to publish the tag and GitHub release. See [Releases](https://laravel-pbac.duxt.page/go/contributing/releases).

## Agent instructions

Agent guidance lives in [AGENTS.md](AGENTS.md); Claude Code 2.1.277+ reads it directly, but only while no `CLAUDE.md` or `CLAUDE.local.md` sits in the working directory or above it — don't commit one.

## License

Contributions are licensed under the [MIT License](LICENSE).
