# schema-parity

Shows that this module's migrations create the same tables as
[laravel-pbac](https://github.com/kirchDev/laravel-pbac) does for the same
settings — the claim a shared database rests on.

```bash
tools/schema-parity/run.sh
```

It needs Docker and Go, and the network for the first run: it pulls
`postgres:17-alpine`, `mysql:8.4` and `mariadb:11.8`, builds a PHP image and
installs laravel-pbac with Composer. It starts its own database servers on a
network of its own and removes them when it ends.

## What it compares

For each engine — SQLite, PostgreSQL, MySQL and MariaDB — and each scenario it
prepares two databases, migrates one with this module and the other with
laravel-pbac, and dumps both with the same code (`schema-parity dump`): every
column with its type, nullability, default and collation, every index with its
columns and their collations, every foreign key and check, and the roles as
they are stored. The two dumps have to be identical.

On SQLite the collation of a column is the one a comparison with it uses, read
by comparing, since SQLite doesn't list it. `go test ./...` in this directory
shows that a table or an index with another collation dumps differently.

| Scenario                     | Starts from                                             | Keys |
| :--------------------------- | :------------------------------------------------------ | :--- |
| `fresh-id`                   | An empty database                                       | id   |
| `fresh-uuid`                 | An empty database                                       | uuid |
| `fresh-ulid`                 | An empty database                                       | ulid |
| `upgrade-id`                 | laravel-pbac 0.7 tables with rows, organisations off    | id   |
| `upgrade-organisations-id`   | laravel-pbac 0.7 tables with roles of two organisations | id   |
| `upgrade-organisations-uuid` | The same                                                | uuid |

The upgrades name `organisation` as the morph type the organisation roles
become roles of: `Upgrade.OrganisationMorphType` here, the published
conversion migration on the PHP side.

The run prints one line per comparison, the differences where there are any,
and exits 1 when any comparison differs.

## Settings

| Variable                  | Default                                  | What it sets                                      |
| :------------------------ | :--------------------------------------- | :------------------------------------------------ |
| `PBAC_PHP_VERSION`        | `0.8.0`                                  | The laravel-pbac version to compare with.         |
| `PBAC_PHP_LEGACY_VERSION` | `0.7.2`                                  | The version whose tables the upgrades start from. |
| `PBAC_PHP_REPOSITORY`     | `https://github.com/kirchDev/laravel-pbac` | Where Composer takes laravel-pbac from; a local checkout's absolute path works too. |
| `PBAC_PARITY_ENGINES`     | `sqlite pgsql mysql mariadb`             | The engines to run on.                            |
| `PBAC_PARITY_WORK`        | a new temporary directory                | Where the PHP projects and the dumps are kept; reuse it to skip the Composer install. |

The tool is a module of its own, so the database drivers it needs stay out of
the library's `go.mod`.
