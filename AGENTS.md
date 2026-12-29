# laravel-go-pbac

A Go **library module**, not an app: policy-based access control for [Laravel for Go](https://laravel.com/go/docs) (`go.laravel.com`) — roles, permissions, roles of a context, a per-request cache, decision traces. Module `github.com/kirchDev/laravel-go-pbac`, package `pbac`. It follows Laravel for Go's package guide (https://laravel.com/go/docs/packages). There is no host app: each test builds its own application with `newApp` in `helpers_test.go` (`laraveltest.New`, `RefreshDatabase`) on in-memory SQLite.

## Commands

- `go test ./...`, `gofmt -s -l .` (must print nothing; fix with `gofmt -s -w .`), `go vet ./...`, `golangci-lint run`.
- `pnpm check` / `check:fix` — oxlint + oxfmt over JS, JSON, YAML and Markdown, the TypeScript typecheck, and the permission-policy parity check.
- The full local check is `pnpm check && test -z "$(gofmt -s -l .)" && go vet ./... && golangci-lint run && go test ./...`.
- Use Conventional Commits. Commitlint enforces them. Use `--no-verify` only when explicitly asked.
- `dev` accepts signed commits only. Keep commit signing enabled. If signing fails, stop and report it.
- bumpthis uses `bumpthis.toml` to prepare releases on `main`. Merging the release PR publishes the `v{version}` tag and GitHub release. The Go module proxy serves the tagged module.

## Architecture

- `pbac.go` wires everything: `New` / `Register` read `Config` from `app.Env()`, apply the configure functions, validate, then register the service (`From(ctx)`), the migrations and the commands. `Register` assigns, never appends, so running it twice is harmless.
- A check runs `PBAC.inspect` (`authorize.go`) → the per-unit-of-work store (`cache.go`, `laravel.Once`), keyed on actor + ability + active contexts + target with its context declaration → `grantingRole` (`query.go`), the single source of truth.
- The active contexts are a context value (`contexts.go`), set only by `WithContexts`; nothing else resolves them, and with none set only global roles count. A role lives in one `Place` — global, or one context.
- Table names, column names and key types come from `Config.Schema` at run time — in the queries and in the migrations. That is why `Role` and `Permission` are plain structs over `db.Table`, not models, whose table is fixed by their type.
- `migrations` cannot import `pbac`, and its migrations also run through a plain `db.Migrator`, so they never look up the service: `migrations.For(schema)` closes over the schema, and `migrations.All` is `For(DefaultSchema())`.
- `Key` (`key.go`) holds an integer or a text key and binds per `KeyType`.

## Things that are easy to get wrong

- Every write to roles, permissions, grants or assignments calls `ForgetCached`. A new write path that skips it serves stale decisions for the rest of the request.
- The set of active contexts and the record's context declaration are part of the cache key. That is the isolation between contexts — keep it.
- Inside a database transaction (`db.InTransaction`) nothing is remembered and nothing is answered from memory: a rollback would leave the decision behind.
- A role change works in exactly one `Place`, resolved before any write, and takes the holder's lock (`Tables.AssignmentLocks`) inside its transaction. With no place named and not exactly one active context it fails; it never falls back to the global roles.
- `Inspect` returning `nil` means "not managed, the application decides" (`ManageExistingPermissionsOnly`) — never deny there.
- The migrations keep laravel-pbac's names (`0001_01_01_<sequence>_<name>`) and produce its schema for the same settings, so a shared database counts them as run. Don't rename them; a new migration takes the next sequence number.
- Types, indexes and checks differ per engine exactly as laravel-pbac's do: partial unique indexes on PostgreSQL and SQLite, virtual columns on MySQL and MariaDB, the grant check on PostgreSQL only. `tools/schema-parity/run.sh` compares the result on the four engines; run it after touching a migration. Raw SQL quotes configured identifiers through the dialect.
- A migration that can refuse a database checks everything first and changes nothing when it does, and every step is guarded so an interrupted run can be rerun.
- Errors the package returns carry a `StatusCode()`; don't return a bare `errors.New` from a public function where a typed error fits.
- `laravel.Once` panics without an application scope: tests take their context from `client.Context()`.
- Tests that capture logs swap the default `slog` logger and therefore never call `t.Parallel()`.
- Console output from `Info`, `Success` and errors goes to stderr; assert it with `AssertErrorOutputContains`.
- Code comments explain the why on their own terms — don't justify code by pointing at the PHP package.
