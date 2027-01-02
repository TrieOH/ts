# The backend contract

What a backend made with `ts` looks like, so the generators, the scaffolders and the docs all agree. This is a first version; it grows with each phase of the ts plan.

## Finding a backend

There is no manifest. A backend is the folder that holds `api-spec.yml`; the tools walk up from where they run until they find one. Its Go module name comes from its `go.mod`. Every path below is fixed by convention and kept in one place, `internal/layout`.

## Layout

| Path | Who writes it |
| --- | --- |
| `api-spec.yml` | You: info, shared components, `/health` and `/docs/openapi.yml`. Feature paths are not listed here. |
| `internal/features/<name>/spec.yml` | You: the feature's paths, the components only it uses, the problems only it answers. |
| `internal/features/<name>/operations.go` | You: the feature's code. It calls the queries on `gen/db`'s `DB`. |
| `internal/features/<name>/handlers.go` | You, only for a handler the generator can't write: methods of a `Handlers` type, with `NewHandlers(ops *Operations) *Handlers`. A hand-written handler always wins. |
| `internal/app/app.go` | You: what the backend is made of. `main.go` runs its `New`, and the tests open the same one. |
| `internal/app/build.go` | You: the wiring, in plain Go. |
| `internal/features/<name>/jobs.go` | You, or `ts add job`: the feature's jobs, as a `Jobs() jobs.List` of its `Operations`. |
| `tests/features/<name>/` | You: the feature's tests that need a database. `ts` writes none. A unit test stays next to the code. |
| `internal/jobs` | You: the jobs that involve several features. |
| `gen/jobs` | Generated (jobgen): `Queue`, with a typed call for each job. |
| `gen/server` | Generated (gluegen, strictmount): the handlers that only translate between the request and the operation, the `Server` that embeds every feature's, and `New`, one parameter per feature, so a feature left out of `Build` is a compile error. |
| `gen/openapi` | Generated (oapi-codegen, strictmount): types, routes, the strict server, `Mount`. |
| `gen/client` | Generated (clientgen), for tests: a method for each operation, which sends a real request through the kit's `testclient`. It takes what the operation needs, and gives its model or its problem. What has no model is a type of its own, like `client.ListTodosParams`, so a test never imports `gen/openapi`. It checks the status the spec says. An operation that can work with several takes the one the test wants as its last argument. |
| `gen/api-spec.yml` | Generated (problemgen): the bundled spec. |
| `problems.yml` | You: the backend's own problems. Its presence turns the problems part on. |
| `gen/problems`, `gen/errs` | Generated (problemgen): problem constructors, docs, the error mapper, the named errors. |
| `db/migrations`, `db/queries` | You: the schema and the queries. Their presence turns the db part on. |
| `sqlc.yaml` | You: sqlc's config, needed with `db/`. `ts gen` runs `sqlc generate` with it (sqlc must be on `PATH`). |
| `gen/db` | Generated: sqlc's `Queries`, and `db.gen.go`, the `DB` that ts's sqlc plugin writes over them (`ts sqlc-plugin`). |
| `gen/cachetags` | Generated (gluegen): a function or a constant for each name in `x-cache-tags` and `x-cache-purge`. |
| `cloudflare/` | You: the Worker in front of the container. Its presence turns the cloudflare part on, and problemgen writes `cloudflare/src/routes.ts` (committed). |

A Solid front end in `front/` gets three files in `gen/<api>` (frontgen), when its package has the backend's name and depends on its TypeScript client, a package called `<api>-api`. They import that client, and the forms import Solid, and nothing else.

- `queries.ts`: a query for each read, and a mutation for each write. A write refreshes the reads that share its first tag. The front end can choose others with `refresh`, or change what is loaded with `update` and `change`, without loading it again.
- `errors.ts`: the name of every problem, `readError` to find it in what the client threw, and `errorTexts` for the app's own words. When the front end has a `src/errors.ts`, `ts gen` lists the errors of the routes it uses that have no text there.
- `forms.ts`: a form for each write with a JSON body, with the rules of its schema. A field inside of another is `keys.client_id` or `items[0].quantity`. A `PATCH` sends only what changed. An emptied field is sent as null when null clears it, as `""` when it's a text that takes one, and is refused as required otherwise. An error whose name has a field's name in it, like `event-slug-taken`, shows on that field.

Everything generated is in `gen/`, which is never committed and never edited. `routes.ts` is the one exception: it belongs to the Worker, and is committed. `ts gen` deletes what versions before `gen/` left elsewhere.

## Parts

| Part | On when | What it brings |
| --- | --- | --- |
| core | always | the layout above without the optional rows |
| problems | `problems.yml` exists (a shared `../problems.yml` is read too when it exists) | problem constructors, the mapper, `x-problems` on operations and their check |
| db | `db/` exists | sqlc and its `DB`, the postgres module |
| auth | the spec declares a security scheme | the IdentityX module and its error cases in the mapper |
| jobs, email | the module is listed in `internal/app/app.go` | the job manager and the email module |
| cloudflare | `cloudflare/` exists | the Worker and its route list |

With problems off, a spec that lists `x-problems` or `x-before-handler` is refused, and every error is answered as a generic 500.

## Queries

Each query in `db/queries` becomes a method of `db.DB`, a concrete type that an operation gets in its `Deps`. There is no repo and no `ports` package between them.

- It runs in the transaction its context carries (`DB.WithTx`, or `DB.InTx` to give a result back), or on the pool.
- It fails with a named error: the one of `-- @not_found` when no row matches, and the one of the violated constraint (its problem's `constraints`, or `-- @conflict constraint=ErrX`).
- A table's whole row comes back as the model of the same name, `-- @returns` names another one.
- `ts gen` refuses an annotation that names an error no problem declares, or a constraint no migration does.
- It also refuses a `UNIQUE`, `CHECK` or `EXCLUDE` in the migrations that no problem lists in its `constraints`, because violating one would answer 500. `ts status` lists foreign keys with a name too.

An interface is for what is outside the backend, and lives next to the code that calls it.

`ts help queries` has every annotation.

## Markers

`!path`, `!body`, `!json`, `!list` and `!empty` are the short form of the URL's parameters, a request body or an answer in a `spec.yml`. `ts gen` replaces each with its OpenAPI block, so `gen/api-spec.yml` and everything made from it is plain OpenAPI. A normal block always works in their place. A parameter of the URL that nothing declares and no `!path` stands for is refused too, so none is ever added without a sign. Any other marker, or one in the wrong spot, is refused.

`ts help spec` has every one.

## Handlers

gluegen calls the operation named after the `operationId`, and fills its parameters by name from the request. A parameter called `caller` is who is signed in: the generated handler reads it with the one `func(context.Context) (T, error)` of its type's package, on an operation whose `security` asks for someone.

`x-cache-tags: [Todo(res.id), Todos]` names what a cached response holds and `x-cache-purge` what a write changed. `ts gen` writes the names to `gen/cachetags`, for code that needs one, and refuses a purge that no read has. Each argument is an input of the request, a field of the result or a word in quotes, and an entry with several goes in quotes: `"Page(list_id, res.kind)"`.

## Jobs

A job is a line in a feature's list: a name, when it runs, and a function. `ts gen` reads the lists from the source, so every entry is written out: a name in quotes, an interval like `6*time.Hour`, a method of the package. Code queues a job with an id or a type of `models`, because the typed call is in another package.

`server.New` gathers the features' lists, and `Build` hands them to the job manager (`kit/backend/jobs`) with `d.Jobs.Start(srv)`. The manager refuses two jobs with one name, runs what the queue delivers, retries it, and runs the schedule. What carries the queue is the deploy's to say, and it knows no job: its clock only sends an interval.

A job queued in a transaction goes once it commits (`kit/commit`).

## Caching

One set of names says what is cached and what drops it, wherever it's kept:

- **At the edge:** a route's `x-cache-tags` and `x-cache-purge`.
- **In memory:** a query's `-- @cache 60s Todo(id)` and `-- @purge Todo(id)`. The generated DB keeps the result over [Otter](https://github.com/maypok86/otter) (`kit/cache`).

Purging a name drops it in both. In a transaction that waits for the commit, and a cached query reads the database and keeps nothing.

`ts gen` refuses a name that is purged and nothing holds, and a result kept under a name nothing purges. `@cache 60s` without a name says that expiring is enough. `ts cache` lists everything.

## Dead code

`ts doctor` type-checks the generated backend and fails when it declares something nothing uses: a config field, a `Deps` field, an interface method, a query. It also finds `gen/openapi` in hand-written code, operations that only call another one, and a Worker (`cloudflare/`) whose committed route list no longer matches the spec.

## Escape hatches

- A hand-written handler in `handlers.go` replaces the generated one (webhooks need the raw body, for example).
- A problem switch passed to `problems.Mapper(app)` answers an error the spec can't express.
- Raw routes (WebSocket, SSE, MCP) are mounted in `Build`, outside the spec.
- Middlewares passed to `Mount(r, srv, chains, mws...)` run before the request is decoded (`httpserver.CaptureRawBody`).
- `Build` can run any boot code a backend needs.
- A module only one backend needs stays in that backend.

## What the tools never touch

Once written, `operations.go`, models and hand-written handlers belong to you. The tools only add new files and, at known spots, lines of wiring.
