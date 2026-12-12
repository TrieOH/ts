# The backend contract

What a backend made with `ts` looks like, so the generators, the scaffolders and the docs all agree. This is a first version; it grows with each phase of the ts plan.

## Finding a backend

There is no manifest. A backend is the folder that holds `api-spec.yml`; the tools walk up from where they run until they find one. Its Go module name comes from its `go.mod`. Every path below is fixed by convention and kept in one place, `internal/layout`.

## Layout

| Path | Who writes it |
| --- | --- |
| `api-spec.yml` | You: info, shared components, `/health` and `/docs/openapi.yml`. Feature paths are not listed here. |
| `internal/features/<name>/spec.yml` | You: the feature's paths, the components only it uses, the problems only it answers. |
| `internal/features/<name>/operations.go`, `repo.go` | You: the feature's code. |
| `internal/features/<name>/handlers.go` | You, only for a handler the generator can't write. A hand-written handler always wins. |
| `internal/features/<name>/handlers.gen.go` | Generated (gluegen): handlers that only translate between the request and the operation. |
| `internal/app/build.go` | You: the wiring, in plain Go. |
| `internal/app/server.gen.go` | Generated (strictmount): the server type embedding every feature's handlers, and `newServer`, one parameter per feature, so a feature left out of `Build` is a compile error. |
| `internal/openapi/*.gen.go` | Generated (oapi-codegen, strictmount): types, routes, the strict server, `Mount`. |
| `api-spec.gen.yml` | Generated (problemgen): the bundled spec. |
| `problems.yml` | You: the backend's own problems. Its presence turns the problems part on. |
| `internal/problems/problems.gen.go`, `errs/errs.gen.go` | Generated (problemgen): problem constructors, docs, the error mapper, the named errors. |
| `db/migrations`, `db/queries` | You: the schema and the queries. Their presence turns the db part on. |
| `sqlc.yaml` | You: sqlc's config, needed with `db/`. `ts gen` runs `sqlc generate` with it (sqlc must be on `PATH`). |
| `internal/sqlc` | Generated (sqlc). |
| `cloudflare/` | You: the Worker in front of the container. Its presence turns the cloudflare part on, and problemgen writes `cloudflare/src/routes.ts` (committed). |

Generated files are not committed, except `routes.ts`.

## Parts

| Part | On when | What it brings |
| --- | --- | --- |
| core | always | the layout above without the optional rows |
| problems | `problems.yml` exists (a shared `../problems.yml` is read too when it exists) | problem constructors, the mapper, `x-problems` on operations and their check |
| db | `db/` exists | sqlc, the postgres module, repos |
| auth | the spec declares a security scheme | the IdentityX module and its error cases in the mapper |
| jobs, email | the module is listed in `main.go` | the jobs and email modules |
| cloudflare | `cloudflare/` exists | the Worker and its route list |

With problems off, a spec that lists `x-problems` or `x-before-handler` is refused, and every error is answered as a generic 500.

## Escape hatches

- A hand-written handler in `handlers.go` replaces the generated one (webhooks need the raw body, for example).
- A problem switch passed to `problems.Mapper(app)` answers an error the spec can't express.
- Raw routes (WebSocket, SSE, MCP) are mounted in `Build`, outside the spec.
- Middlewares passed to `Mount(r, srv, chains, mws...)` run before the request is decoded (`httpserver.CaptureRawBody`).
- `Build` can run any boot code a backend needs.
- A module only one backend needs stays in that backend.

## What the tools never touch

Once written, `operations.go`, `repo.go`, models and hand-written handlers belong to you. The tools only add new files and, at known spots, lines of wiring.
