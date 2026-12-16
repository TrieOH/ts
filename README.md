# ts

**Make and generate production Go backends without the boilerplate.**

`ts` is an interactive CLI and runtime kit for Go backends — inspired by Laravel Artisan and `create-t3-app`. It scaffolds clean vertical-slice services, wires OpenAPI specs to typed Go handlers, enforces RFC 9457 problem responses, and lets you turn capabilities on incrementally.

- **Spec-first, zero hand-written router glue**: `ts gen` bundles OpenAPI specs, runs `sqlc`, generates typed handlers/problems, and verifies that every error you return is declared.
- **Interactive or scripted**: Run bare `ts` for a context-aware menu and guided prompts (`↑↓`, `Space`, `Enter`, `Esc` to go back, `Ctrl+C` cancels cleanly), or pass flags + `-y` for CI and scripts.
- **Transactional by default**: If a scaffold or spec change fails validation, `ts` rolls everything back and leaves your working tree untouched.
- **Monorepos or standalone microservices**: Start a multi-backend workspace (`api/<name>`, `services/<name>`) or scaffold a single standalone service right in `.`.
- **Fast**: Full `ts gen` + static error-flow verification runs in sub-second time.

---

## Install

Requires **Go 1.27+**. Optional tools: [`just`](https://just.systems) (for the generated `justfile`), [`sqlc`](https://sqlc.dev) (when using the `db` part), and `pnpm` (when using the `cloudflare` part).

```sh
go install github.com/TrieOH/ts/cmd/ts@latest
```

Or run a pinned version without installing:

```sh
go run github.com/TrieOH/ts/cmd/ts@v0.4.0 help
```

---

## Quickstart

```sh
# 1. Create a new app (or just run `ts` for the interactive wizard)
ts new app breakfast --backend yogurt --problems --db -y
cd breakfast

# 2. Add a feature and a route
ts add feature tasks -y
ts add route tasks POST /tasks --body CreateTask --response Task --one --status 201 -y

# 3. Boot it
cp api/yogurt/.example.env api/yogurt/.env
just run yogurt
```

Your backend is now listening on `:8080` with:
- `GET /health` — health check
- `GET /docs/openapi.yml` — live bundled OpenAPI spec
- `POST /tasks` — wired to a typed `CreateTask` stub in `internal/features/tasks/operations.go` returning a valid RFC 9457 `501 Not Implemented` response until you implement it.

---

## Topologies

### Monorepo (multiple backends)

`ts new app` creates a Go workspace (`go.work`) with your first backend under `api/<name>` and a `justfile` that discovers all backends automatically.

```sh
ts new backend billing --db --jobs           # creates api/billing
ts new backend services/orders --email       # custom path — also discovered by ts gen & just
ts gen                                       # generates every backend in the repo
just test                                    # runs tests across all backends
```

### Standalone / Polyrepo Microservice

You don't need a `go.work` workspace to use `ts`. Inside any empty (or freshly `git init`'d) repo:

```sh
ts new backend . --name orders --problems --db -y
```

This creates a self-contained Go module, `problems.yml`, `Dockerfile`, and `.gitignore` directly at the repo root.

---

## Modular Parts

Turn parts on when creating an app/backend (`--db --auth ...`) or add them later at any time with `ts add <part>`:

| Part | What it adds |
| --- | --- |
| `problems` | RFC 9457 problem responses, `errs/`, `problems.yml`, and static `problemgen check` verification |
| `db` | PostgreSQL (`pgx/v5`), goose migrations (`db/migrations/`), `sqlc` (`db/queries/` → `internal/sqlc/`) |
| `auth` | Authentication & authorization middleware (`x-before-handler.scopes`, security schemes) |
| `jobs` | Background job runner (`internal/jobs/`) |
| `email` | SMTP / transactional email wiring |
| `cloudflare` | Cloudflare Worker gateway & Container deployment config (`cloudflare/`) |

```sh
ts add db auth         # turn on parts later inside any backend
```

---

## Commands & Built-in Guides

| Command | Description |
| --- | --- |
| `ts` | Context-aware interactive menu (adapts to empty dir, repo root, or inside a backend) |
| `ts new app [dir]` | Create a workspace repo with its first backend |
| `ts new backend [dir]` | Add a backend (`api/<name>` for bare names, exact path if `/` is given, or `.` for standalone) |
| `ts add feature [name]` | Scaffold a vertical feature slice (`models`, `ports`, `repo`, `operations`, `spec.yml`, migrations/queries) |
| `ts add route [feature] [METHOD] [path]` | Add an OpenAPI operation, stub its Go handler, and regenerate (`--body`, `--response`, `--one`/`--list`/`--optional`, `--param`, `--query`, `--security`, `--scope`, `--cache`) |
| `ts add problem [slug]` | Declare a feature or shared RFC 9457 problem (`--status`, `--title`, `--detail`, `--error`, `--constraint`) |
| `ts add migration [name]` | Add a numbered goose SQL migration in `db/migrations/` |
| `ts add [part...]` | Enable parts (`problems`, `db`, `auth`, `jobs`, `email`, `cloudflare`) |
| `ts gen [--spec-only] [dir...]` | Run `sqlc`, `problemgen`, `oapi-codegen`, `gluegen`, `strictmount`, and `problemgen check` |
| `ts help [topic]` | Show command usage or a built-in topic guide |
| `ts version` / `--version` / `-v` | Print the installed `ts` version |

### Built-in Topic Guides

Need an example of how a layer works? Run `ts help <topic>`:

```sh
ts help models       # domain structs, JSON tags, and x-go-type binding
ts help migrations   # goose Up/Down SQL migrations
ts help queries      # sqlc query annotations & type overrides
ts help ports        # storage/adapter interfaces for unit testing
ts help repo         # wrapping sqlc.Queries & database.ErrorHandler
ts help operations   # implementing route handlers & returning domain errors
ts help spec         # api-spec.yml vs feature spec.yml, scopes & caching
ts help problems     # RFC 9457 problems, errs/, and problemgen check
ts help parts        # overview of optional backend parts
```

Global flags: `-y` / `--yes` (non-interactive; uses args, flags, and defaults) and `--verbose` (stream underlying tool output).

---

## Backend Layout

```text
api/<name>/
├── cmd/<name>/             # entrypoint
├── api-spec.yml            # root OpenAPI spec (security, scopes, info)
├── problems.yml            # backend problem bindings (with --problems)
├── db/
│   ├── migrations/         # goose SQL migrations (with --db)
│   └── queries/            # sqlc SQL queries (with --db)
├── models/                 # domain structs (bound via x-go-type)
├── ports/                  # storage & external adapter interfaces
├── errs/                   # named domain errors (with --problems)
└── internal/
    ├── app/                # dependency wiring (build.go)
    ├── config/             # typed env config (.example.env)
    ├── features/<f>/       # vertical slice: spec.yml, operations.go, repo.go
    └── openapi/, problems/, sqlc/   # generated by `ts gen` (gitignored)
```

For the full layout, generation contract, and escape hatches, see [docs/contract.md](docs/contract.md).

---

## Developing `ts`

This repository holds two Go modules so backends don't pull generator dependencies into their runtime builds:

| Module | Path | Purpose |
| --- | --- | --- |
| `github.com/TrieOH/ts` | `.` | The `ts` CLI (`cmd/ts`) and generators/scaffolding (`internal/`) |
| `github.com/TrieOH/ts/kit` | `kit/` | Runtime packages imported by generated backends (`backend`, `httpserver`, `database`, `validator`, `authz`, `config`, `jobs`, `email`, `telemetry`) |

- The repo's `go.work` wires both modules together locally. Pass `--kit /path/to/ts/kit` to `ts new app` or `ts new backend` when testing unreleased kit changes.
- Run unit tests with `go test ./...`, end-to-end smoke tests with `go test -tags smoke ./internal/smoke/`, and linter with `golangci-lint run`.
- **Releasing**: If `kit/` changed, tag `kit/vX.Y.Z` first, bump `go.mod` to point at it, then tag `vX.Y.Z` (`go install` rejects modules whose `go.mod` contains a `replace`).
