package main

import (
	"fmt"
	"regexp"
	"slices"
	"strings"

	"github.com/TrieOH/ts/internal/scaffold"
)

// command is one ts command's help page: what it takes, what ts writes and
// what's left for you. Its flags are also the ones parse accepts for it.
type command struct {
	path     string // "add route"
	args     string // "[feature] [METHOD] [path]"
	summary  string
	flags    []string // the flags it takes, as --name lines with their help
	writes   []string // what ts writes or edits
	you      []string // what's left to write by hand
	examples []string
}

var partFlags = "--problems --db --auth --jobs --email --cloudflare   parts to turn on (ts help parts)"

var commands = []command{
	{
		path: "new app", args: "[dir]", summary: "a repo (the app) with its first backend",
		flags: []string{
			"--backend B   the first backend's name (api/<B>)",
			"--module M    its Go module (default: B)",
			"--kit K       use a local kit checkout instead of the published kit",
			partFlags,
		},
		writes: []string{
			"<dir>/go.work, justfile, compose.yml, tools.versions, README.md, .gitignore",
			"<dir>/api/<backend>/: the backend (see ts help new backend)",
		},
		you: []string{
			"cp api/<backend>/.example.env api/<backend>/.env, and fill it in",
			"just run <backend>",
		},
		examples: []string{"ts new app shop --backend shopd --problems --db"},
	},
	{
		path: "new backend", args: "[dir]", summary: "another backend in this app (api/<name> by default)",
		flags: []string{
			"--name N      the backend's name (default: the folder's)",
			"--module M    its Go module (default: N)",
			"--kit K       use a local kit checkout",
			partFlags,
		},
		writes: []string{
			"api/<name>/: api-spec.yml, cmd/<name>/main.go, internal/app, Dockerfile, .example.env, go.mod (pinning ts as a tool)",
			"go.work: a use line; compose.yml: the backend's service, and <name>-db with the db part",
		},
		you: []string{
			"cp .example.env .env, and fill it in",
			"ts add feature",
		},
		examples: []string{"ts new backend billing --db", "ts new backend services/orders --problems"},
	},
	{
		path: "new front", args: "[name]", summary: "a front end in this app, in front/<name>: it runs, and has no look",
		writes: []string{
			"front/<name>/: Solid, its router and Vite, with one blank page; and it installs them",
			"when a backend has that name, and the app has a client for it (<name>-api), it depends on the client",
		},
		you:      []string{"everything people see", "how it signs people in, how its requests travel, and where it's deployed"},
		examples: []string{"ts new front shop"},
	},
	{
		path: "add page", args: "[address]", summary: "a blank page in a front end; it isn't tied to a route of the API",
		flags: []string{
			"address: /events/:eventId, where :name is a part that changes",
			"--title T   the page's title (default: from the address)",
			"--front F   the front end, by its folder's name (default: the one you're in)",
		},
		writes:   []string{"front/<front>/src/routes/<address>/index.tsx, which is yours from then on"},
		you:      []string{"the page"},
		examples: []string{"ts add page /events/:eventId/members --title Membros"},
	},
	{
		path: "add lib", args: "[what]", summary: "find a library by its name or by what it does, and install it in a front end",
		flags: []string{"--front F   the front end, by its folder's name (default: the one you're in)"},
		writes: []string{
			"package.json, with the app's own package manager: from its catalog, or into it when it has one; and the library's types, when they come apart",
			"the ones this app uses already come first, and one made for another framework or version can't be picked",
			"what you look for is sent to registry.npmjs.org; -y takes an exact name",
		},
		examples: []string{"ts add lib qr code", "ts add lib qrcode -y"},
	},
	{
		path: "add feature", args: "[name]", summary: "a feature (a vertical slice) with no routes yet",
		writes: []string{
			"internal/features/<name>/spec.yml, operations.go",
			"models/<name>.go: the feature's model, empty",
			"with db: db/migrations/NNN_create_<name>.sql, db/queries/<name>.sql, tests/features/<name>/operations_test.go (testing on a real Postgres)",
			"with problems: x-shared-errors gets Err<Model>NotFound → not-found",
		},
		you: []string{
			"the model's fields (ts help models)",
			"with db: the table in the migration, then its queries (ts help workflow)",
			"ts add route <name>",
		},
		examples: []string{"ts add feature todos"},
	},
	{
		path: "add route", args: "[feature] [METHOD] [path]", summary: "an operation, its Operations stub and its handler",
		flags: []string{
			"path: /widgets/{widget_id}, and ?name&other for query params",
			"--op name            the operationId (default: from the method and path)",
			"--description D      a description for /docs (none by default: the summary shows)",
			"--body Schema|none   the request body",
			"--response Schema|none",
			"--one | --list | --optional   one item, {items: [...]}, or 204 when there's nothing",
			"--status 200|201|202|204",
			"--tag T",
			"--param name=type[@import]    a path param's type ({x_id} defaults to uuid.UUID)",
			"--query name=type[,required]  a query param (repeatable)",
			"--security default|public|scheme[,scheme]   --scope S   --cache",
			"--add-query          with db, also add its query (ts help add query)",
			"types: string int int64 int32 float64 bool uuid.UUID time.Time []T, schema:Name, param:SharedParam, or any Go type (with @import)",
		},
		writes: []string{
			"the operation in internal/features/<feature>/spec.yml, with x-problems: [not-implemented] (and new schemas, with their models)",
			"an Operations method in operations.go: a stub that answers 501 Not Implemented until you write it",
			"the handler (gen/server), and build.go's wiring on a feature's first route",
		},
		you: []string{
			"the operation's body in operations.go",
			"with db: the query it calls (ts help workflow)",
			"then ts gen --fix takes not-implemented out of x-problems, and ts clean strips the stub markers",
		},
		examples: []string{
			"ts add route todos GET /todos --response Todo --list",
			"ts add route todos POST /todos --body NewTodo --response Todo --status 201",
			"ts add route todos GET '/todos/{todo_id}' --response Todo --one",
		},
	},
	{
		path: "add problem", args: "[slug]", summary: "a problem, or a named error answered by a shared one",
		flags: []string{
			"--status N  --title T  --detail TEXT  --error ErrX",
			"--feature F       declare it in that feature's spec.yml",
			"--shared          answer --error with the shared problem <slug>",
			"--constraint C    answer a violated Postgres constraint with it (repeatable)",
		},
		writes: []string{
			"problems.yml, the feature's spec.yml, or api-spec.yml's x-shared-errors (--shared)",
			"gen/errs and gen/problems, regenerated",
		},
		you: []string{
			"return the error from the operation",
			"list the slug in its x-problems (ts gen --fix adds it)",
		},
		examples: []string{
			`ts add problem todo-title-taken --status 409 --detail "a todo with this title already exists" --constraint todos_title_unique`,
			`ts add problem not-found --shared --error ErrTodoNotFound --detail "todo not found"`,
		},
	},
	{
		path: "add migration", args: "[name]", summary: "the next goose migration",
		writes: []string{"db/migrations/NNN_<name>.sql, with -- +goose Up and Down"},
		you: []string{
			"the SQL (ts help migrations)",
			"ts gen (it checks the migrations), then just migrate <backend>",
		},
		examples: []string{"ts add migration add_todo_due_at"},
	},
	{
		path: "add query", args: "[feature] [Name]", summary: "a query skeleton",
		flags: []string{
			"--kind one|many|exec   what it returns (default: from the name)",
			"--table T              target SQL table (default: inferred from Name against migrations, else feature)",
			"--route                also add the route that calls it (Get, List, Create, Update, Delete)",
		},
		writes: []string{
			"the query's skeleton at the end of db/queries/<feature>.sql: at column 1, with @name params, SQL sqlc accepts as is",
		},
		you: []string{
			"the query's SQL (the feature's table has to exist first)",
			"ts gen --fix then makes it a method of gen/db's DB, and the operation of the same name call it (ts help queries)",
		},
		examples: []string{"ts add query todos ListTodos --route", "ts add query todos GetTodo"},
	},
	{
		path: "add job", args: "<feature> <name>", summary: "a job: something the feature does on its own",
		flags: []string{
			"--with A:T    what code queues it with: an id (delivery_id:uuid), a string, an int, or a type of models",
			"--daily       it runs every day instead",
			"--every H     it runs that often instead, in hours: 6h",
			"--give-up F   the function that runs once its retries end (with --with)",
		},
		writes: []string{
			"the feature's jobs.go: the job's line in Jobs(), and its functions, empty",
			"gen/jobs: the call that queues it",
		},
		you: []string{
			"the functions: a job may run twice, so running it again has to be harmless",
			"queue it, with o.Queue.<Feature><Name>(ctx, ...)",
		},
		examples: []string{
			"ts add job webhooks webhook.deliver --with delivery_id:uuid --give-up fail",
			"ts add job webhooks redrive --every 6h",
		},
	},
	{
		path: "add failed-jobs", summary: "the table where the job manager keeps jobs that failed for good (off by default)",
		writes: []string{"a migration with the failed_jobs table"},
		you: []string{
			"turn it on in main.go, with how long they are kept: jobs.Module(cfg.Jobs, jobs.KeepFailed(30*24*time.Hour))",
			"what a job was queued with can be private: it's kept until then, and never shown",
		},
		examples: []string{"ts add failed-jobs"},
	},
	{
		path: "jobs", args: "[dir...]", summary: "every job, when it runs and where it is; or one thing done with them",
		writes: []string{
			"nothing. These start the backend you're in, with its .env, do one thing and stop:",
			"ts jobs run <name> [JSON]: runs a job now, once, with what it's queued with",
			"ts jobs failed: the jobs that failed for good (with ts add failed-jobs)",
			"ts jobs retry <id>: runs one of those again",
		},
		examples: []string{"ts jobs", "ts jobs run webhook.redrive", `ts jobs run webhook.deliver '"0198c2d0-0000-7000-8000-000000000001"'`},
	},
	{
		path: "cache", args: "[dir...]", summary: "what each backend caches, for how long, and what drops it",
		writes: []string{
			"nothing. It lists each name with what is kept under it, in memory (a query's @cache) and at the edge (a route's x-cache-tags),",
			"and what drops it (@purge, x-cache-purge)",
		},
		examples: []string{"ts cache", "ts cache api/billing"},
	},
	{
		path: "add", args: "[part...]", summary: "turn parts on in an existing backend",
		writes: []string{"the part's files, internal/app/config.go, cmd/<name>/main.go, api-spec.yml and .example.env; with db, compose.yml's <name>-db"},
		you:    []string{"what it prints under By hand:", "copy the new variables from .example.env into .env"},
		examples: []string{
			"ts add db jobs",
			"ts add cloudflare",
		},
	},
	{
		path: "gen", args: "[dir...]", summary: "generate each backend: the one you're in, every one below, or the ones named; or a front end's files",
		flags: []string{
			"--spec-only   only bundle the spec, and write the problems package and the front ends' files",
			"--fix         propose the mechanical fixes (x-problems drift, a string enum with no Go type, a column whose model has a type of its own, an operation with a query of its name); shows a diff and asks first (-y applies)",
		},
		writes: []string{"gen/: the bundled spec, openapi, problems, errs, db and server", "front/<app>/gen/<api>: queries.ts, errors.ts and forms.ts, for a Solid front end with the backend's name that depends on its client, <api>-api"},
		you:    []string{"nothing: run it after changing a spec, a problems file, a migration or a query"},
		examples: []string{
			"ts gen",
			"ts gen --fix",
		},
	},
	{
		path: "clean", args: "[dir...]", summary: "strip the stub markers from operations you've written",
		writes:   []string{"operations.go: the stub's doc line and nolint directive, on methods that no longer answer 501; it shows a diff and asks first (-y applies)"},
		examples: []string{"ts clean"},
	},
	{
		path: "status", args: "[dir...]", summary: "what's left or wrong in this app: read-only, fast, per backend and front end",
		flags: []string{"--json   the report as JSON, for CI"},
		writes: []string{"nothing. It reports operations that still answer 501, stub markers left, queries nothing calls, constraints no problem maps (a violation answers 500), migrations the database hasn't applied (when it's reachable), empty models, migrations and query files, a .env missing variables, missing tools or ones off their tools.versions pin, and a running ts other than the one the backend pins; with the command that fixes each",
			"in a front end: gen/ missing, errors with no text in src/errors.ts, and routes of the API it doesn't use"},
		examples: []string{"ts status", "ts status --json"},
	},
	{
		path: "doctor", args: "[dir...]", summary: "what each backend declares and nothing uses; it fails when there is any, for CI (ts check is the same)",
		flags: []string{"--json   the findings as JSON"},
		writes: []string{
			"nothing. It type-checks the generated backends, so run ts gen first, and it finds:",
			"DEAD_CONFIG: an app.Config field nothing reads",
			"DEAD_DEPS: a Deps field its feature never uses",
			"DEAD_PORT: an interface method nobody calls",
			"DEAD_SQL: a query nothing outside tests runs",
			"LEAKED_OPENAPI: gen/openapi imported outside Build and a feature's handlers.go",
			"DOUBLE_HOP: an operation that only calls another one",
			"NO_CLOCK: a job with a schedule that no cron of the Worker fires, so it never runs",
			"STALE_ROUTES: a Worker's cloudflare/src/routes.ts that doesn't match the spec",
			"in a front end, only when you name it or are inside it:",
			"DEAD_EXPORT: something exported that nothing uses",
			"DEAD_LIB: a library nothing imports",
		},
		you:      []string{"delete what it names, or run ts gen for stale routes"},
		examples: []string{"ts doctor", "ts doctor --json api/billing"},
	},
	{
		path: "contract", args: "[dir...]", summary: "what this branch changes in each backend's API, for whoever calls it",
		flags: []string{"--against REF   the git revision to compare with (default: origin/main)"},
		writes: []string{
			"nothing. A schema comes from a Go type, so an edit in models/ can change the API; it lists what a client would notice:",
			"+ added, - removed, ~ changed: paths, fields, types, limits, and what is required",
		},
		examples: []string{"ts contract", "ts contract --against main api/billing"},
	},
	{
		path: "log", summary: "ts's own log of the latest run in this app (or the last N)",
		flags: []string{
			"-n N, --n N   the last N runs",
			"--path        only print the log folder",
		},
		writes:   []string{"nothing: every run is logged in $XDG_STATE_HOME/ts (~/.local/state/ts), never in the repo, with its answers, the plan, the tools' full output and the error; the last 50 runs per project are kept"},
		examples: []string{"ts log", "ts log -n 3", "ts log --path"},
	},
	{path: "version", summary: "show ts's version"},
	{path: "help", args: "[topic|command]", summary: "this help, a guide, or a command's page"},
}

var flagName = regexp.MustCompile(`--([a-z][a-z-]*)`)

// flagNames are the flags c takes, read from its page.
func (c command) flagNames() []string {
	var out []string
	for _, l := range c.flags {
		for _, m := range flagName.FindAllStringSubmatch(l, -1) {
			out = append(out, m[1])
		}
	}
	return out
}

// lookupCommand is the command whose path the words start with, longest
// first: ts add route todos GET /x --help is add route's page.
func lookupCommand(words []string) (command, bool) {
	best, found := command{}, false
	for _, c := range commands {
		p := strings.Fields(c.path)
		if len(p) <= len(words) && slices.Equal(p, words[:len(p)]) && len(p) > len(strings.Fields(best.path)) {
			best, found = c, true
		}
	}
	if found && best.path == "add" && len(words) > 1 && !slices.Contains(scaffold.PartNames, words[1]) {
		return command{}, false
	}
	return best, found
}

// page is c's help page.
func (c command) page() string {
	var b strings.Builder
	fmt.Fprintf(&b, "ts %s", c.path)
	if c.args != "" {
		b.WriteString(" " + c.args)
	}
	b.WriteString(" — " + c.summary + "\n")
	section := func(title string, lines []string) {
		if len(lines) == 0 {
			return
		}
		b.WriteString("\n" + title + "\n")
		for _, l := range lines {
			b.WriteString("  " + l + "\n")
		}
	}
	section("Flags:", append(slices.Clone(c.flags), "-y            take the arguments, flags and defaults without asking"))
	section("ts writes:", c.writes)
	section("You write:", c.you)
	section("Examples:", c.examples)
	return strings.TrimRight(b.String(), "\n")
}

// groupPage lists the commands under a word, for ts help add or ts help new.
func groupPage(word string) (string, bool) {
	var lines []string
	for _, c := range commands {
		if strings.HasPrefix(c.path, word+" ") || (c.path == word && word == "add") {
			l := "  ts " + c.path
			if c.args != "" {
				l += " " + c.args
			}
			lines = append(lines, fmt.Sprintf("%-44s %s", l, c.summary))
		}
	}
	if len(lines) == 0 {
		return "", false
	}
	return "ts " + word + ":\n\n" + strings.Join(lines, "\n") + "\n\nts help " + word + " <what> shows a command's page.", true
}
