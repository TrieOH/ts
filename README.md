# ts

**Make and generate production Go backends without the boilerplate.**

`ts` is an interactive CLI and runtime kit for Go backends — inspired by Laravel Artisan and `create-t3-app`. It scaffolds clean vertical-slice services, wires OpenAPI specs to typed Go handlers, enforces RFC 9457 problem responses, and lets you turn capabilities on incrementally.

- **Spec-first, zero hand-written router glue**: `ts gen` bundles OpenAPI specs, runs `sqlc`, generates typed handlers/problems, and verifies that every error you return is declared.
- **Interactive or scripted**: Run bare `ts` for a context-aware menu and guided prompts (`↑↓`, `Space`, `Enter`, `Esc` to go back, `Ctrl+C` cancels cleanly), or pass flags + `-y` for CI and scripts.
- **Transactional by default**: If a scaffold or spec change fails validation, `ts` rolls everything back and leaves your working tree untouched.
- **One layout for one API or many**: `ts new app` makes the repo (`go.work`, `justfile`, `tools.versions`) with its first backend in `api/<name>`; add more with `ts new backend`.
- **Fast**: Full `ts gen` + static error-flow verification runs in sub-second time.

---

## Install

Requires **Go 1.27+**, [`just`](https://just.systems) (the app's recipes) and Docker with compose (the dev stack). With the `db` part, [`sqlc`](https://sqlc.dev); with the `cloudflare` part, `pnpm`. Each app pins its tool versions in `tools.versions`, and each backend pins `ts` itself as a Go tool (`go tool ts`).

```sh
go install github.com/TrieOH/ts/cmd/ts@latest
```

Or run a pinned version without installing:

```sh
go run github.com/TrieOH/ts/cmd/ts@v0.7.3 help
```

---

## Quickstart

Run `ts` in any directory and it adapts to where you are — or jump straight into a subcommand and follow the prompts:

```sh
# 1. Create an app with its first backend (pick its name and parts as you go)
ts new app breakfast
cd breakfast

# 2. Configure it: with the db part, fill in at least the Postgres password
cp api/<backend>/.example.env api/<backend>/.env

# 3. Run it in compose (its Postgres is started and migrated first)
just run <backend>
```

Your backend is now listening on `127.0.0.1:8080` with:
- `GET /health` — health check
- `GET /docs/openapi.yml` — live bundled OpenAPI spec

Then add to it from inside the backend: `ts add feature`, `ts add route`. A new route answers an RFC 9457 `501 Not Implemented` until you write its operation; `ts help workflow` walks a feature end to end, and `ts status` says what's left.

> **Tip:** Running bare `ts` opens a menu that fits where you are: outside an app, it only offers a new app; at the app root, a new backend, `ts gen` and adding to a backend; inside a backend, adding features, routes, problems, migrations or parts.

---

## Topologies

### Monorepo (multiple backends)

`ts new app` creates a Go workspace (`go.work`) with your first backend under `api/<name>` and a `justfile` that discovers all backends automatically.

```sh
ts new backend                 # interactive prompt: name (api/<name> or custom path like services/orders) & parts
ts gen                         # generates every backend in the repo
just test                      # runs tests across all backends
```

---

## Modular Parts

Pick the parts you want during `ts new app` / `ts new backend`, or turn them on later at any time with `ts add`:

| Part | What it adds |
| --- | --- |
| `problems` | RFC 9457 problem responses, `gen/errs`, `problems.yml`, and static `problemgen check` verification |
| `db` | PostgreSQL (`pgx/v5`), goose migrations (`db/migrations/`), `sqlc` (`db/queries/` → `gen/db`'s `DB`, with named errors and models) |
| `auth` | Authentication & authorization middleware (`x-before-handler.scopes`, security schemes) |
| `jobs` | Background jobs, declared in each feature's `jobs.go` |
| `email` | SMTP / transactional email wiring |
| `cloudflare` | Cloudflare Worker gateway & Container deployment config (`cloudflare/`) |

```sh
ts add                 # interactively toggle additional parts inside any backend
```

---

## Commands & Built-in Guides

| Command | Description |
| --- | --- |
| `ts` | Interactive menu: outside an app it offers only `new app`; at the app root, `new backend`, gen and adding to a backend; inside a backend, the `add` commands and gen |
| `ts new app` | Create a workspace repo with its first backend |
| `ts new backend` | Add a backend to the app (run it inside an app) |
| `ts new front` | Add a Solid front end to the app, in `front/<name>`: it runs, and has no look |
| `ts add page` | Add a blank page to a front end |
| `ts add lib` | Find a library by what it does, and install it in a front end |
| `ts add feature` | Scaffold a vertical feature slice (`models`, `operations`, `spec.yml`, migrations/queries) |
| `ts add route` | Add an OpenAPI operation, stub its Go handler, and regenerate |
| `ts add problem` | Declare a feature or shared RFC 9457 problem |
| `ts add migration` | Add a numbered goose SQL migration in `db/migrations/` |
| `ts add query` | Add a query skeleton (at column 1, `@name` params); `ts gen --fix` makes the operation of that name call it |
| `ts add` | Enable additional parts (`problems`, `db`, `auth`, `jobs`, `email`, `cloudflare`) |
| `ts gen` | Run `sqlc`, `problemgen`, `oapi-codegen`, `clientgen`, `gluegen`, `strictmount`, and `problemgen check`; `--fix` proposes the x-problems fixes as a diff |
| `ts clean` | Strip the stub markers from operations you've written (shows a diff first) |
| `ts status` | What's left or wrong in the app: stubs, unused queries, unmapped constraints, pending migrations, `.env`, tools (read-only; `--json` for CI) |
| `ts doctor` | What each backend declares and nothing uses: config fields, `Deps` fields, interface methods, queries; and a Worker route list that is out of date; it fails when there is any (for CI; `--json`) |
| `ts log` | `ts`'s own log of the latest run here: answers, the tools' full output, the error (kept in `~/.local/state/ts`) |
| `ts help [topic]` | Show command usage, a command's page (`ts help add route`) or a built-in topic guide |
| `ts version` | Print the installed `ts` version |

### Built-in Topic Guides

Every command has a page with its flags, what `ts` writes and what's left for you: `ts help add route`, or `ts add route --help`. Need an example of how a layer works? Run `ts help <topic>`:

```sh
ts help workflow     # a feature end to end: migration, query, route, run
ts help env          # .env, compose, just run / migrate
ts help routes       # spec shape, the list envelope, status codes, the 501 stub
ts help features     # the vertical slice layout
ts help models       # domain structs, and the schemas ts gen writes from them
ts help migrations   # goose Up/Down SQL migrations
ts help queries      # queries, their annotations (named errors, models) & type overrides
ts help operations   # implementing route handlers & returning domain errors
ts help spec         # api-spec.yml vs feature spec.yml, scopes & caching
ts help problems     # RFC 9457 problems, gen/errs, and problemgen check
ts help parts        # overview of optional backend parts
```

> **Scripting & CI:** Every command also accepts positional arguments, flags, and `-y` / `--yes` to skip prompts (plus `--verbose` to stream underlying tool output). Run `ts help` for the full flag reference.

---

## Front ends

`ts gen` also writes for a Solid front end in `front/` that has a backend's name and depends on its TypeScript client (`<name>-api`, which another tool generates). In `gen/<name>/`, never committed:

- `queries.ts`: every read with its key, and every write, which refreshes what it changed
- `forms.ts`: a form for each write, with the backend's rules
- `errors.ts`: every error by its name, for the app to give it a text

They draw nothing, and work next to what the front end already has. `ts status` and `ts doctor` check a front end when you are in it.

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
├── models/                 # domain structs, which the spec's schemas come from
├── gen/                    # written by `ts gen` (gitignored): spec, openapi, server, problems, errs, db
└── internal/
    ├── app/                # what it is made of (app.go), wiring (build.go)
    ├── config/             # typed env config (.example.env)
    └── features/<f>/       # vertical slice: spec.yml, operations.go
```

For the full layout, generation contract, and escape hatches, see [docs/contract.md](docs/contract.md). For the queues, caches and databases `ts` could support one day, see [docs/extending.md](docs/extending.md).

---

## Developing `ts`

This repository holds two Go modules so backends don't pull generator dependencies into their runtime builds:

| Module | Path | Purpose |
| --- | --- | --- |
| `github.com/TrieOH/ts` | `.` | The `ts` CLI (`cmd/ts`) and generators/scaffolding (`internal/`) |
| `github.com/TrieOH/ts/kit` | `kit/` | Runtime packages imported by generated backends (`backend`, `httpserver`, `database`, `validator`, `authz`, `cache`, `config`, `jobs`, `email`, `patch`, `telemetry`, `values`) |

- The repo's `go.work` wires both modules together locally. Pass `--kit /path/to/ts/kit` to `ts new app` or `ts new backend` when testing unreleased kit changes.
- Run unit tests with `go test ./...`, end-to-end smoke tests with `go test -tags smoke ./internal/smoke/`, and linter with `golangci-lint run`.
- **Releasing**: If `kit/` changed, tag `kit/vX.Y.Z` first, bump `go.mod` to point at it, then tag `vX.Y.Z` (`go install` rejects modules whose `go.mod` contains a `replace`).
