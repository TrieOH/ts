package main

import (
	"errors"
	"fmt"
	"slices"
	"strings"
)

type helpEntry struct {
	name    string
	aliases []string
	body    string
}

var helpTopics = []helpEntry{
	{
		name:    "workflow",
		aliases: []string{"start", "loop"},
		body: `Workflow — from a feature to a route that answers

With the db part, one feature end to end (ts writes the files in brackets,
you write the rest; scripts and agents should pass -y):

  1. ts add feature todos -y    [spec.yml, operations.go, models/todos.go,
                                 001_create_todos.sql, db/queries/todos.sql]
  2. the table in db/migrations/001_create_todos.sql, the fields in
     models/todos.go
  3. ts gen                     [checks the migrations with sqlc]
  4. ts add route todos GET /todos --response Todo --list --add-query
                                [the operation, a stub answering 501, the
                                 handler; the ListTodos query's skeleton]
  5. the query's SQL in db/queries/todos.sql (-- name: at column 1, @name
     params), or ts add query todos ListTodos for one without a route
  6. ts gen --fix -y            [sqlc and DB.ListTodos, which gives
                                 models.Todo; the operation calls it, and
                                 x-problems follows]
  7. anything the fix left as a TODO, and the operation's own logic:
     ts help queries, operations
  8. ts clean -y                [strips the stub markers]
  9. just db todo               [starts the database and applies the migration]
 10. just run todo              [the backend in compose, on 127.0.0.1:8080]

Without the db part, skip the migration and the query.`,
	},
	{
		name:    "env",
		aliases: []string{"run", "envs", "dotenv"},
		body: `Env and run — .env, compose and the database

Each backend reads its configuration from the environment. .example.env
lists every variable (with [required], [optional] or [local]); copy it once:

  cp api/todo/.example.env api/todo/.env     # then fill it in

With the db part, fill in at least <PREFIX>_POSTGRES_PASSWORD: compose's
Postgres creates its role with it. Then, from the app root:

  just run todo         the backend in compose, its Postgres (todo-db) started
                        and migrated first; it answers on 127.0.0.1:8080
  just up / just down   every backend
  just db todo          start todo-db and migrate it
  just migrate todo     apply the migrations (status lists them)

A missing variable stops the backend at startup with the list of what's
unset. ts never migrates on its own: the API doesn't either.`,
	},
	{
		name:    "routes",
		aliases: []string{"route"},
		body: `Routes — operations in a feature's spec.yml

ts add route declares an operation in internal/features/<feature>/spec.yml
and stubs its Operations method; ts help add route lists its flags.

  ts add route todos GET /todos --response Todo --list
  ts add route todos GET '/todos/{todo_id}' --response Todo --one
  ts add route todos POST /todos --body NewTodo --response Todo --status 201

What a route answers:
  --one        the schema itself
  --list       {items: [...]}: the Operations method returns []models.Todo
  --optional   the schema, or 204 when there's nothing (a nil pointer)
  no response  204

Path params ({todo_id}) default to the standard library's uuid.UUID; query
params (?status&limit) are pointers, nil when left out. Status codes
default from the method: 201 for a POST with a body, 200 otherwise.

A new route answers 501 Not Implemented until you write its operation: see
ts help operations.`,
	},
	{
		name:    "features",
		aliases: []string{"feature", "slice", "port", "ports"},
		body: `Features — vertical slices in internal/features/<feature>/

A feature keeps everything for one resource together:

  internal/features/todos/spec.yml        its operations, schemas, problems
  internal/features/todos/operations.go   the business logic (you write it)
  models/todos.go                         the model the spec binds to
  db/migrations/, db/queries/todos.sql    its tables and queries

ts gen writes its handlers to gen/server, next to everything else it
generates: gen/ is never committed, and never edited.

internal/app/build.go passes each feature with routes to server.New. Code
you edit never imports gen/openapi: operations take and return models,
and call the queries on gen/db's DB, which gives them back.

There is no repo and no ports folder. An interface belongs next to the code
that calls it, and only for something outside the backend (another service,
the mail server), so a test can stand in for it.`,
	},
	{
		name:    "models",
		aliases: []string{"model"},
		body: `Models — domain structs in models/<feature>.go

Each feature has a models/<feature>.go file defining its Go domain structs
with json tags.

In internal/features/<feature>/spec.yml, a schema only names its struct, and
ts gen writes the rest of it from the Go type:

  Task: { x-go-type: models.Task }

  the field's type       the schema's type; a pointer can be null
  json:"title"           its name; omitempty: it may be left out;
                         json:"-": clients never see it
  validate:"required"    a request must have it (see below)
  validate:"min=1,max=9" its limits; email, url, passwd, oneof=a b and the
                         like are its format or values
  // @ text              the description clients read, above a type or field
  example:"Buy milk"     an example
  // @type []string      the JSON type, when Go's doesn't tell it
                         (json.RawMessage is an object without it)
  // @format password    a hint that no validate rule gives

In the body of a PATCH, a field left out stays as it is. Null clears a
patch.Field (kit/patch) and does nothing to a pointer, so there the schema
only lets null in a patch.Field.

Any other comment is private. In a request, a field is required when its tag
says so, and also when it's no pointer and has no omitempty. Say required in
the tag only if 0, false and "" are wrong too: the validator refuses them.

A type can carry its own rules, so its fields only say required. The kit has
types.Email, URL, Image, Password and Slug (kit/types). Declare the ones only
this backend has in models/types.go:

  type Handle string

  func (h Handle) Normalize() Handle // optional, first: its one form
  func (Handle) Rules() string { return "min=2,max=39" }
  func (h Handle) Validate() error   // optional, last: what no rule can say

ts gen reads Rules without running it, so it only returns a text. Keep a limit
that means nothing elsewhere, like max=200, in the field's tag.

A request body can be the input an operation takes. What comes from the path
is json:"-", and the generated handler fills it by name:

  type CreateTaskInput struct {
      ListID uuid.UUID ` + "`json:\"-\"`" + `
      Title  string    ` + "`json:\"title\" validate:\"required\"`" + `
  }

A schema that says more than its x-go-type is taken as it's written.

Example (models/tasks.go):

  package models

  import (
      "time"
      "uuid" // the standard library's, not github.com/google/uuid
  )

  type Task struct {
      ID        uuid.UUID ` + "`json:\"id\"`" + `
      Title     string    ` + "`json:\"title\"`" + `
      Done      bool      ` + "`json:\"done\"`" + `
      CreatedAt time.Time ` + "`json:\"created_at\"`" + `
  }

Enums: a string enum schema in spec.yml (type: string, enum: [...]) is a
plain string in Go until it's bound to a type, and then its values would be
checked by hand, on top of the spec and the table's CHECK. ts gen warns
about one, and ts gen --fix binds it: it writes models.<Schema> (a string
type with a constant per value, Valid and Values) and the schema's
x-go-type. Use that type in your models' fields; request validation then
answers any other value with the validation problem, before the operation
runs, so operations never re-check it.`,
	},
	{
		name:    "migrations",
		aliases: []string{"migration"},
		body: `Migrations — goose SQL files in db/migrations/

Migrations are numbered SQL files run by goose, each with -- +goose Up and
-- +goose Down sections. Add a new one with:

  ts add migration add_task_priority

Use Postgres UUID primary keys and explicit constraint names so unique/FK
violations can be mapped to named domain errors (see ts help problems).

Example (db/migrations/001_create_tasks.sql):

  -- +goose Up
  CREATE TABLE tasks (
      id         UUID        PRIMARY KEY DEFAULT gen_random_uuid(),
      title      TEXT        NOT NULL,
      done       BOOLEAN     NOT NULL DEFAULT FALSE,
      created_at TIMESTAMPTZ NOT NULL DEFAULT now(),
      CONSTRAINT tasks_title_unique UNIQUE (title)
  );

  -- +goose Down
  DROP TABLE tasks;

After editing migrations and db/queries/*.sql, run ts gen so sqlc picks up
the new schema.`,
	},
	{
		name:    "queries",
		aliases: []string{"query", "repo", "repos", "db"},
		body: `Queries — sqlc SQL files in db/queries/

Write Postgres queries in db/queries/<feature>.sql with sqlc annotations
(:one, :many, :exec, :execrows, :batchexec), then run ts gen. Each one
becomes a method of gen/db's DB, which the operations call:

  todo, err := o.DB.GetTodo(ctx, id)      // *models.Todo, error

A query runs in the transaction its context carries, and on the pool without
one. The DB opens it, and an error rolls it back:

  err := o.DB.WithTx(ctx, func(ctx context.Context) error { ... })

InTx does the same for a function that has a result:

  todo, err := o.DB.InTx(ctx, func(ctx context.Context) (*models.Todo, error) { ... })

The -- name: line must start at column 1, or sqlc doesn't see it (ts gen
says which line).

Params are named with @name, never $1 (don't mix the two in one query); cast
where Postgres can't tell the type, like ANY(@ids::uuid[]). A nullable
column already comes out as a pointer; sqlc.narg(name) makes a param
nullable.

A whole row of todos comes out as models.Todo, field by field by name; any
other row as the struct sqlc makes. ts's own annotations go right under the
query's -- name line, and above the first query they are the file's default:

  -- @not_found ErrTodoNotFound     no row is that error (:one), or none
                                    affected (:execrows)
  -- @optional                      no row is nil, and no error (:one)
  -- @conflict todos_title_key=ErrTitleTaken
                                    a constraint's error, when it isn't the
                                    one its problem declares
  -- @returns models.TodoWithOwner  another model for its rows, or row for
                                    sqlc's own
  -- @item todo_id                  the param that names a failed item
                                    (:batchexec)
  -- @queue                         also write QueueX, to send it in a batch
  -- @cache 60s Todo(id)            keep the result in memory that long, under
                                    that name (:one, :many); without a name,
                                    until it expires
  -- @purge Todo(id)                drop what is kept under that name, here and
                                    at the edge, once the transaction commits

A name is one of yours, about params of the query, res.fields of its row or
words in quotes. The same name in a spec's x-cache-tags and x-cache-purge is the
same thing: ts cache lists them all. Every process has its own memory, so the
time you give is how long another one may be wrong. A write that changes the data
and has no @purge isn't noticed.

ts gen refuses an error no problem declares and a constraint no migration
does. It also refuses a UNIQUE, CHECK or EXCLUDE of the migrations that no
problem lists, because violating one would answer 500.

In a model, db:"column" names a field's column when they differ, and
db:",optional" lets some queries leave it out. A field that is a struct of
the models is filled from the same row. A method Derive() on the model runs
on each row.

Example (db/queries/tasks.sql):

  -- @not_found ErrTaskNotFound

  -- name: GetTask :one
  SELECT * FROM tasks WHERE id = @id;

  -- name: ListTasksByIDs :many
  SELECT * FROM tasks WHERE id = ANY(@ids::uuid[]);

  -- name: ClaimTask :one
  -- @optional
  UPDATE tasks SET owner_id = @owner_id
  WHERE id = @id AND owner_id IS NULL
  RETURNING *;

A PATCH that keeps what it leaves out (kit/patch.Field) reads one flag for
each field null can clear:

  SET description = CASE WHEN @set_description::bool
                    THEN @description ELSE description END

sqlc.yaml already maps Postgres types to plain Go ones: uuid → uuid.UUID (the
standard library's), int4 → int, timestamptz → time.Time, jsonb →
json.RawMessage, and a nullable column → a pointer (*time.Time). ts gen --fix
adds the columns whose model has a type of its own, like an enum.`,
	},
	{
		name:    "operations",
		aliases: []string{"op", "ops", "operation"},
		body: `Operations — business logic in internal/features/<feature>/operations.go

ts add route stubs a method on Operations that returns
httpserver.ErrNotImplemented: the route answers 501 Not Implemented until
you write it. ts add route says so, and ts gen lists every operation that
still does. Once it's written, ts gen --fix takes not-implemented out of
its x-problems, and ts clean strips the stub's doc line and nolint
directive.

An operation is named after its operationId, and the generated handler calls
it with what the request carries, by name. A param called caller gets who is
signed in, on a route that asks for it (security: in the spec):

  func (o *Operations) ListMyTasks(ctx context.Context, caller *idx.Identity) ([]models.Task, error)

Deps holds what the feature needs (filled in internal/app/build.go): the DB,
and an interface for each thing outside the backend. Return named domain
errors from gen/errs — the generated handler translates them to RFC 9457
problem responses. Any other error becomes HTTP 500.

Example (internal/features/tasks/operations.go):

  type Deps struct {
      DB *db.DB
  }

  type Operations struct{ Deps }

  func (o *Operations) GetTask(ctx context.Context, taskID uuid.UUID) (*models.Task, error) {
      return o.DB.GetTask(ctx, taskID)
  }

  func (o *Operations) CreateTask(ctx context.Context, body models.NewTask) (*models.Task, error) {
      if strings.TrimSpace(body.Title) == "" {
          return nil, errs.ErrInvalidTaskTitle
      }
      return o.DB.CreateTask(ctx, body.Title)
  }

Test it on a real Postgres (kit/testdb), so the query is tested with it:
tests/features/<feature>/operations_test.go starts one. A test that needs no
database goes next to the code.`,
	},
	{
		name:    "spec",
		aliases: []string{"specs", "openapi"},
		body: `Spec — api-spec.yml and internal/features/<feature>/spec.yml

api-spec.yml holds backend-wide metadata, shared schemas/parameters,
securitySchemes, and x-shared-errors. Each feature owns its paths, local
schemas, and feature problems in internal/features/<feature>/spec.yml.

Key extensions:
  x-go-type            binds a schema directly to models.<Type> in Go
                       and, on its own, writes the schema from it
                       (see ts help models)
  x-problems           problem slugs this operation can return (checked by ts gen)
  x-before-handler     auth scopes required before the handler runs
  x-cache-tags         what a cached response holds, by a name you choose
  x-cache-purge        what a write changed: [Task(res.id), Tasks]
                       (Name, Name(input) or Name(res.field), and with
                       several arguments, in quotes: "Name(a, res.b)")

Example (internal/features/tasks/spec.yml):

  paths:
    /tasks/{task_id}:
      get:
        operationId: getTask
        parameters: !path
        x-problems: [not-found]
        x-before-handler:
          scopes: [tasks:read]
        responses:
          200: !json Task

The URL's parameters, a body and an answer each have a marker, and ts gen
writes the OpenAPI block it stands for:

  parameters: !path                    every {name} of the URL that isn't
                                       declared next to it: the parameter a
                                       spec declares with that name (this
                                       feature's first), or a UUID for a
                                       {..._id}
  requestBody: !body CreateTaskInput   JSON, required
  responses:
    201: !json Task                    that schema
    200: !list Task                    { "items": [...] }
    204: !empty                        nothing

Next to other parameters, !path is an item of the list: - !path. ts gen
refuses a {name} that nothing declares and no !path stands for.

The name after a marker is a schema's, from any of the backend's specs. An answer's
description is the operation's summary. A route that needs more, like a CSV or
its own description, writes the normal block for that part, next to the others.

Use ts add route to add operations, then ts gen to bundle gen/api-spec.yml
and regenerate handlers.`,
	},
	{
		name:    "problems",
		aliases: []string{"problem"},
		body: `Problems — RFC 9457 errors, gen/errs, and problemgen check

Domain errors are declared as RFC 9457 problems and mapped to Go sentinel
errors in gen/errs. Three scopes exist:
  api/problems.yml                     shared across backends (mapped via x-shared-errors)
  problems.yml                         backend-wide problems
  internal/features/<f>/spec.yml       feature-local problems

A problem's name says its slug, its title and its Go error, so write one of
them only when it differs. This one is title-taken, Title Taken and
ErrTitleTaken (with members, the typed error TitleTakenError):

  TitleTaken:
    x-problem:
      status: 409
      description: "Another task has this title."
      detail: "a task with this title already exists; pick another one"

The slug is part of the API: when you rename a problem, keep its old slug.

Add a problem (or map a new error to a shared one) with ts add problem:

  ts add problem duplicate-title --status 409 --title "Duplicate title" \
      --detail "a task with this title already exists" \
      --error ErrDuplicateTitle --constraint tasks_title_unique
  ts add problem not-found --shared --error ErrTaskNotFound --detail "task not found"

Then list the slug on any operation that can return it:

  x-problems: [not-found, duplicate-title]

ts gen runs problemgen check to verify every error returned by an operation
is declared in its x-problems.

Errors returned by custom authenticators (httpserver.Authenticators) need
mapping too, or they answer 500. Map them to a shared auth problem:

  ts add problem invalid-token --shared --error ErrInvalidSession --detail "invalid session"`,
	},
	{
		name:    "jobs",
		aliases: []string{"job", "queue", "schedule"},
		body: `Jobs — what a feature does on its own

A feature lists its jobs in jobs.go: each one's name, when it runs and the
function that does it. It's the only place a job is declared.

  func (o *Operations) Jobs() jobs.List {
      return jobs.List{
          jobs.On("webhook.deliver", o.Deliver, jobs.GiveUp(o.Fail)),
          jobs.Every(6*time.Hour, "webhook.redrive", o.Redrive),
          jobs.Daily("webhook.forget", o.Forget),
      }
  }

ts add job writes the line and the empty functions. ts gen writes gen/jobs, a
typed call for each: o.Queue.WebhookDeliver(ctx, id). A job queued inside a
transaction goes once that commits; jobs.After(d) makes it wait, and
jobs.BeforeCommit() sends it at once, so a queue that refuses it rolls the
transaction back.

A job that involves several features goes in internal/jobs, with a Jobs method
of its own. Build hands them all to the job manager: d.Jobs.Start(srv, erase).

A job may run twice, or out of order, so running it again has to be harmless.
One that fails is retried 10 times over a few hours; jobs.Permanent(err) says
that no retry can fix it.

The name is how the queue knows a job. Renaming it loses the ones waiting, and
renaming its function doesn't.

Where jobs run is the deploy's to say: in the process (JOBS_URL empty), or on
a queue outside, whose clock only sends how often: "24h". ts jobs lists them.`,
	},
	{
		name:    "parts",
		aliases: []string{"part"},
		body: `Parts — optional backend capabilities

Turn parts on when creating a backend or add them later with ts add <part>:

  problems     RFC 9457 problem details (problems.yml, gen/errs)
  db           Postgres with goose migrations and sqlc (db/, sqlc.yaml)
  auth         IdentityX JWT/JWKS and API key securitySchemes
  jobs         the job manager (ts help jobs)
  email        transactional email config and sender
  cloudflare   Cloudflare Worker gateway in front of the container (cloudflare/)

Examples:

  ts new app myapp --backend shop --problems --db --auth
  ts add db jobs
  ts add cloudflare

ts add <part> scaffolds the part's files, updates config/.example.env/build.go,
runs ts gen, and prints any remaining By hand: steps.`,
	},
}

func topicNames() []string {
	names := make([]string, len(helpTopics))
	for i, t := range helpTopics {
		names[i] = t.name
	}
	return names
}

func lookupHelpTopic(name string) (string, bool) {
	key := strings.ToLower(strings.TrimSpace(name))
	for _, t := range helpTopics {
		if t.name == key || slices.Contains(t.aliases, key) {
			return t.body, true
		}
	}
	return "", false
}

// helpTopicArg says whether the command line asks for help, and about
// what: ts help add route, ts add route --help, ts add route -h and ts add
// help all ask for add route's page.
func helpTopicArg(_ []string, c *cli) (topic string, isHelp bool) {
	if i := slices.Index(c.pos, "help"); i >= 0 {
		words := slices.Delete(slices.Clone(c.pos), i, i+1)
		return strings.Join(words, " "), true
	}
	if !c.bools["help"] {
		return "", false
	}
	return strings.Join(c.pos, " "), true
}

func runHelp(topic string) error {
	topic = strings.TrimSpace(topic)
	if topic == "" {
		fmt.Println(usage)
		return nil
	}
	if body, ok := lookupHelpTopic(topic); ok {
		fmt.Println(body)
		return nil
	}
	words := strings.Fields(strings.ToLower(topic))
	if len(words) == 1 {
		if page, ok := groupPage(words[0]); ok {
			fmt.Println(page)
			return nil
		}
	}
	if c, ok := lookupCommand(words); ok && c.path != "help" {
		fmt.Println(c.page())
		return nil
	}
	msg := fmt.Sprintf("unknown help topic %q; available topics: %s", topic, strings.Join(topicNames(), ", "))
	if s, ok := closest(strings.ToLower(topic), helpCandidates()); ok {
		msg += "; did you mean: ts help " + s + "?"
	}
	return errors.New(msg)
}

// helpCandidates are every topic, alias and command path, for suggestions.
func helpCandidates() []string {
	var out []string
	for _, t := range helpTopics {
		out = append(out, t.name)
		out = append(out, t.aliases...)
	}
	for _, c := range commands {
		out = append(out, c.path)
	}
	return out
}
