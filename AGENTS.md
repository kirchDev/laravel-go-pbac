# laravel-go-pbac

A Go **library module**, not an app: policy-based access control for [Laravel for Go](https://laravel.com/go/docs) (`go.laravel.com`) — roles, permissions, organisation scoping, a per-request cache, decision traces. Module `github.com/kirchDev/laravel-go-pbac`, package `pbac`. It follows Laravel for Go's package guide (https://laravel.com/go/docs/packages). There is no host app: each test builds its own application with `newApp` in `helpers_test.go` (`laraveltest.New`, `RefreshDatabase`) on in-memory SQLite.

## Commands

- `go test ./...`, `gofmt -s -l .` (must print nothing; fix with `gofmt -s -w .`), `go vet ./...`, `golangci-lint run`.
- `pnpm check` / `check:fix` — oxlint + oxfmt over JS, JSON, YAML and Markdown, the TypeScript typecheck, and the permission-policy parity check.
- The gate is `verify` in `.tituskirch-skills.json`.
- Conventional Commits, enforced by commitlint. Never `--no-verify` unless asked. release-please cuts releases on `main`; the tag is the release, the Go module proxy serves it.

## Architecture

- `pbac.go` wires everything: `New` / `Register` read `Config` from `app.Env()`, apply the configure functions, validate, then register the service (`From(ctx)`), the migrations and the commands. `Register` assigns, never appends, so running it twice is harmless.
- A check runs `PBAC.inspect` (`authorize.go`) → the per-unit-of-work store (`cache.go`, `laravel.Once`), keyed on actor + ability + organisation + target → `actorHasPermission` (`query.go`), the single source of truth.
- The active organisation is a context value (`organisation.go`), set only by `WithOrganisation` / `WithoutOrganisation`, with `Config.ResolveOrganisation` as the fallback.
- Table names, column names and key types come from `Config.Schema` at run time — in the queries and in the migrations. That is why `Role` and `Permission` are plain structs over `db.Table`, not models, whose table is fixed by their type.
- Migrations run without the application's context, so they cannot reach the service: `migrations.For(schema)` closes over the schema, and `migrations.All` is `For(DefaultSchema())`.
- `Key` (`key.go`) holds an integer or a text key and binds per `KeyType`.

## Things that are easy to get wrong

- Every write to roles, permissions, grants or assignments calls `ForgetCached`. A new write path that skips it serves stale decisions for the rest of the request.
- The organisation is part of the cache key. That is the tenant isolation — keep it.
- `Inspect` returning `nil` means "not managed, the application decides" (`ManageExistingPermissionsOnly`) — never deny there.
- The migrations keep laravel-pbac's names (`0001_01_01_<sequence>_<name>`) and produce its schema for the same settings, so a shared database counts them as run. Don't rename them; a new migration takes the next sequence number.
- Partial unique indexes exist where the driver supports them (PostgreSQL, SQLite); MySQL and MariaDB get the composite index. Raw SQL quotes configured identifiers through the dialect.
- Errors the package returns carry a `StatusCode()`; don't return a bare `errors.New` from a public function where a typed error fits.
- `laravel.Once` panics without an application scope: tests take their context from `client.Context()`.
- Tests that capture logs swap the default `slog` logger and therefore never call `t.Parallel()`.
- Console output from `Info`, `Success` and errors goes to stderr; assert it with `AssertErrorOutputContains`.
- Code comments explain the why on their own terms — don't justify code by pointing at the PHP package.
