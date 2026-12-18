package main

import (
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
		name:    "models",
		aliases: []string{"model"},
		body: `Models — domain structs in models/<feature>.go

Each feature has a models/<feature>.go file defining its Go domain structs
with json tags.

In internal/features/<feature>/spec.yml, schemas bind directly to those
structs via x-go-type:

  Task:
    x-go-type: models.Task
    x-go-type-import:
      path: <module>/models
    type: object

Because of x-go-type, Go codegen uses models/<feature>.go directly — you do
NOT need to duplicate fields in spec.yml for Go to compile or serialize JSON.
Add OpenAPI properties: in spec.yml only when you want /docs or generated
clients (e.g. TypeScript) to describe the fields.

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
  }`,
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
		aliases: []string{"query"},
		body: `Queries — sqlc SQL files in db/queries/

Write parameterized Postgres queries in db/queries/<feature>.sql using sqlc
annotations (:one, :many, :exec), then run ts gen to generate typed Go code
in internal/sqlc/.

Example (db/queries/tasks.sql):

  -- name: GetTask :one
  SELECT id, title, done, created_at
  FROM tasks
  WHERE id = $1;

  -- name: ListTasks :many
  SELECT id, title, done, created_at
  FROM tasks
  ORDER BY created_at DESC;

  -- name: CreateTask :one
  INSERT INTO tasks (title)
  VALUES ($1)
  RETURNING id, title, done, created_at;

sqlc.yaml already maps Postgres types to plain Go ones, so rows map to
models field by field: uuid → uuid.UUID (the standard library's), int4 →
int, timestamptz → time.Time, jsonb → json.RawMessage, and a nullable
column → a pointer (*time.Time). Add an override there for any other type.`,
	},
	{
		name:    "ports",
		aliases: []string{"port"},
		body: `Ports — storage and adapter interfaces in ports/

ports/<feature>.go defines the interfaces a feature's Operations depend on.
Because Operations.Deps holds ports.<Type>Repo rather than *sqlc.Queries,
you can unit-test internal/features/<feature>/operations_test.go with simple
in-memory fakes — no Postgres required.

Example (ports/tasks.go):

  package ports

  import (
      "context"
      "uuid"

      "<module>/models"
  )

  type TaskRepo interface {
      Get(ctx context.Context, id uuid.UUID) (*models.Task, error)
      List(ctx context.Context) ([]models.Task, error)
      Create(ctx context.Context, title string) (*models.Task, error)
  }

In internal/features/tasks/repo.go, a compile-time assertion keeps the
implementation in sync:

  var _ ports.TaskRepo = (*Repo)(nil)`,
	},
	{
		name:    "repo",
		aliases: []string{"repos", "repository", "repositories"},
		body: `Repo — Postgres adapter in internal/features/<feature>/repo.go

Repo implements ports.<Type>Repo by wrapping *sqlc.Queries and a
database.ErrorHandler (dbe). dbe turns pgx.ErrNoRows into your feature's
not-found error and maps registered Postgres unique/FK/check constraints
into named domain errors.

Use database.Queries(ctx, r.q) so calls automatically join an active
transaction, and database.One / database.Many to map rows to models.

Example (internal/features/tasks/repo.go):

  func (r *Repo) Get(ctx context.Context, id uuid.UUID) (*models.Task, error) {
      row, err := database.Queries(ctx, r.q).GetTask(ctx, id)
      return database.One(row, err, r.dbe, mapTask)
  }

  func mapTask(row sqlc.Task) models.Task {
      return models.Task{
          ID:        row.ID,
          Title:     row.Title,
          Done:      row.Done,
          CreatedAt: row.CreatedAt,
      }
  }`,
	},
	{
		name:    "operations",
		aliases: []string{"op", "ops", "operation"},
		body: `Operations — business logic in internal/features/<feature>/operations.go

ts add route stubs a method on Operations that returns
httpserver.ErrNotImplemented (HTTP 501) until you implement it.

Deps holds the feature's ports (wired in internal/app/build.go). Return
named domain errors from errs/ — the generated handler translates them to
RFC 9457 problem responses. Any other error becomes HTTP 500.

Example (internal/features/tasks/operations.go):

  type Deps struct {
      Tasks ports.TaskRepo
  }

  type Operations struct{ Deps }

  func (o *Operations) GetTask(ctx context.Context, id uuid.UUID) (*models.Task, error) {
      return o.Tasks.Get(ctx, id)
  }

  func (o *Operations) CreateTask(ctx context.Context, body models.NewTask) (*models.Task, error) {
      if strings.TrimSpace(body.Title) == "" {
          return nil, errs.ErrInvalidTaskTitle
      }
      return o.Tasks.Create(ctx, body.Title)
  }`,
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
                       (add properties: only for /docs or generated clients)
  x-problems           problem slugs this operation can return (checked by ts gen)
  x-before-handler     auth scopes required before the handler runs

Example (internal/features/tasks/spec.yml):

  paths:
    /tasks/{task_id}:
      get:
        operationId: getTask
        x-problems: [not-found]
        x-before-handler:
          scopes: [tasks:read]
        responses:
          "200":
            content:
              application/json:
                schema:
                  $ref: "#/components/schemas/Task"

Use ts add route to add operations, then ts gen to bundle api-spec.gen.yml
and regenerate handlers.`,
	},
	{
		name:    "problems",
		aliases: []string{"problem"},
		body: `Problems — RFC 9457 errors, errs/, and problemgen check

Domain errors are declared as RFC 9457 problems and mapped to Go sentinel
errors in errs/. Three scopes exist:
  api/problems.yml                     shared across backends (mapped via x-shared-errors)
  problems.yml                         backend-wide problems
  internal/features/<f>/spec.yml       feature-local problems

Add a problem (or map a new error to a shared one) with ts add problem:

  ts add problem duplicate-title --status 409 --title "Duplicate title" \
      --error ErrDuplicateTitle --constraint tasks_title_unique
  ts add problem not-found --shared --error ErrTaskNotFound

Then list the slug on any operation that can return it:

  x-problems: [not-found, duplicate-title]

ts gen runs problemgen check to verify every error returned by an operation
is declared in its x-problems.`,
	},
	{
		name:    "parts",
		aliases: []string{"part"},
		body: `Parts — optional backend capabilities

Turn parts on when creating a backend or add them later with ts add <part>:

  problems     RFC 9457 problem details (problems.yml, errs/)
  db           Postgres with goose migrations and sqlc (db/, sqlc.yaml)
  auth         IdentityX JWT/JWKS and API key securitySchemes
  jobs         background job queue (internal/jobs/)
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

func helpTopicArg(args []string, c *cli) (topic string, isHelp bool) {
	if c.arg(0) == "help" {
		if len(c.pos) > 1 {
			return c.pos[1], true
		}
		return "", true
	}
	if !c.bools["help"] {
		return "", false
	}
	if len(c.pos) > 0 && len(args) > 0 && (args[0] == "-h" || args[0] == "--help") {
		return c.pos[0], true
	}
	return "", true
}

func runHelp(topic string) error {
	if topic == "" {
		fmt.Println(usage)
		return nil
	}
	body, ok := lookupHelpTopic(topic)
	if !ok {
		return fmt.Errorf("unknown help topic %q; available topics: %s", topic, strings.Join(topicNames(), ", "))
	}
	fmt.Println(body)
	return nil
}
