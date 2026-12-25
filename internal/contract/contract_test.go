package contract

import (
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"testing"
)

const before = `
paths:
  /todos:
    get:
      summary: List them
      parameters:
        - { name: limit, in: query, schema: { type: integer } }
      responses: { "200": { $ref: '#/components/responses/Todos' } }
components:
  schemas:
    Todo:
      type: object
      description: One thing to do.
      required: [id, title]
      properties:
        id: { type: string }
        title: { type: string, maxLength: 100 }
        state: { type: string, enum: [open, done] }
        gone: { type: object, properties: { why: { type: string } } }
`

const after = `
paths:
  /todos:
    get:
      summary: Every one of them
      parameters:
        - { name: limit, in: query, schema: { type: string } }
      responses: { "200": { $ref: '#/components/responses/Todos' } }
    post:
      responses: { "201": { description: Made } }
components:
  schemas:
    Todo:
      type: object
      description: Something to do.
      required: [title]
      properties:
        id: { type: string }
        title: { type: string, maxLength: 200 }
        state: { type: string, enum: [done, closed] }
        due: { type: string, format: date-time }
`

func TestCompare(t *testing.T) {
	got, err := Compare([]byte(before), []byte(after))
	if err != nil {
		t.Fatal(err)
	}
	want := []string{
		"+ Todo.due",
		"- Todo.gone",
		"- Todo.id required",
		"~ Todo.state enum: done, open → closed, done",
		"~ Todo.title maxLength: 100 → 200",
		"~ GET /todos parameters limit schema type: integer → string",
		"+ POST /todos",
	}
	if !slices.Equal(got, want) {
		t.Errorf("got:\n%s\nwant:\n%s", strings.Join(got, "\n"), strings.Join(want, "\n"))
	}
}

func TestCompareIgnoresOrderAndWords(t *testing.T) {
	a := "components: { schemas: { A: { description: x, required: [a, b], x-go-type: models.A } } }"
	b := "components: { schemas: { A: { description: y, required: [b, a], x-go-type: models.B } } }"
	got, err := Compare([]byte(a), []byte(b))
	if err != nil {
		t.Fatal(err)
	}
	if len(got) > 0 {
		t.Errorf("got %v, want nothing", got)
	}
}

// TestCompareReadsEveryWayOfSayingIt pins that a schema written by hand and
// the one its Go type gives are the same when they promise the same.
func TestCompareReadsEveryWayOfSayingIt(t *testing.T) {
	const shared = `
    UUID: { type: string, format: uuid }
    NullableUUID: { type: [string, "null"], format: uuid }
    Part: { type: object, properties: { a: { type: string } } }
`
	byHand := "components:\n  schemas:" + shared + `
    A:
      required: [id]
      properties:
        id: { $ref: '#/components/schemas/UUID', description: Its id }
        owner: { $ref: '#/components/schemas/NullableUUID' }
        part: { allOf: [{ $ref: '#/components/schemas/Part' }] }
        name: { type: string, nullable: true }
        data: { type: object, additionalProperties: true }
    B:
      allOf:
        - $ref: '#/components/schemas/Part'
        - { type: object, required: [b], properties: { b: { type: string } } }
`
	fromGo := "components:\n  schemas:" + shared + `
    A:
      required: [id]
      properties:
        id: { type: string, format: uuid }
        owner: { type: [string, "null"], format: uuid }
        part: { $ref: '#/components/schemas/Part' }
        name: { oneOf: [{ type: string }, { type: "null" }] }
        data: { type: object }
    B: { type: object, required: [b], properties: { a: { type: string }, b: { type: string } } }
`
	got, err := Compare([]byte(byHand), []byte(fromGo))
	if err != nil {
		t.Fatal(err)
	}
	if len(got) > 0 {
		t.Errorf("got:\n%s\nwant nothing", strings.Join(got, "\n"))
	}
	got, err = Compare([]byte(byHand), []byte(strings.Replace(fromGo, `{ type: object }`, `{ type: [object, "null"] }`, 1)))
	if err != nil {
		t.Fatal(err)
	}
	if want := []string{"+ A.data can be null"}; !slices.Equal(got, want) {
		t.Errorf("got %v, want %v", got, want)
	}
}

// TestAgainst pins the reason this exists: a change in a Go struct alone shows
// up as a change for the clients.
func TestAgainst(t *testing.T) {
	repo := t.TempDir()
	root := filepath.Join(repo, "api", "todod")
	write := func(rel, body string) {
		t.Helper()
		err := os.MkdirAll(filepath.Dir(filepath.Join(root, rel)), 0o750)
		if err != nil {
			t.Fatal(err)
		}
		err = os.WriteFile(filepath.Join(root, rel), []byte(body), 0o600)
		if err != nil {
			t.Fatal(err)
		}
	}
	git := func(args ...string) {
		t.Helper()
		args = append([]string{"-C", repo, "-c", "user.name=t", "-c", "user.email=t@example.com", "-c", "commit.gpgsign=false"}, args...)
		out, err := exec.CommandContext(t.Context(), "git", args...).CombinedOutput() //nolint:gosec // the test's own repo
		if err != nil {
			t.Fatalf("git: %v\n%s", err, out)
		}
	}
	git("init", "--quiet", "--initial-branch=main")
	git("commit", "--quiet", "--allow-empty", "-m", "empty")
	git("tag", "empty")
	write("go.mod", "module todod\n")
	write("api-spec.yml", "openapi: 3.1.0\npaths: {}\ncomponents:\n  schemas:\n    Todo: { x-go-type: models.Todo }\n")
	write("models/todo.go", "package models\n\ntype Todo struct {\n\tTitle string `json:\"title\"`\n}\n")
	git("add", ".")
	git("commit", "--quiet", "-m", "todo")

	got, err := Against(t.Context(), root, "main")
	if err != nil {
		t.Fatal(err)
	}
	if len(got) > 0 {
		t.Errorf("nothing changed, and got %v", got)
	}
	t.Setenv("GIT_DIR", filepath.Join(repo, ".git")) // as git runs a hook
	write("models/todo.go", "package models\n\ntype Todo struct {\n\tTitle *string `json:\"name\"`\n}\n")
	got, err = Against(t.Context(), root, "main")
	if err != nil {
		t.Fatal(err)
	}
	if want := []string{"+ Todo.name", "- Todo.title"}; !slices.Equal(got, want) {
		t.Errorf("got %v, want %v", got, want)
	}
	_, err = Against(t.Context(), root, "empty")
	if !errors.Is(err, ErrNewBackend) {
		t.Errorf("err = %v, want ErrNewBackend", err)
	}
	_, err = Against(t.Context(), root, "nope")
	if err == nil || !strings.Contains(err.Error(), "no revision nope") {
		t.Errorf("err = %v, want it to name the revision", err)
	}
}

// Where a parameter is declared means nothing to clients.
func TestCompareReadsAParameterWhereItIsUsed(t *testing.T) {
	const route = "paths: { /todos: { get: { parameters: [%s] } } }\n"
	const id = "{ name: id, in: query, schema: { type: %s } }"
	shared := func(kind string) []byte {
		return []byte(fmt.Sprintf(route, "{ $ref: '#/components/parameters/ID' }") + "components: { schemas: { A: {} }, parameters: { ID: " + fmt.Sprintf(id, kind) + " } }")
	}
	own := fmt.Appendf(nil, route+"components: { schemas: { A: {} } }", fmt.Sprintf(id, "string"))
	for name, c := range map[string]struct {
		before []byte
		want   []string
	}{
		"the same": {shared("string"), nil},
		"another":  {shared("integer"), []string{"~ GET /todos parameters id schema type: integer → string"}},
	} {
		got, err := Compare(c.before, own)
		if err != nil || !slices.Equal(got, c.want) {
			t.Errorf("%s: %q, %v; want %q", name, got, err, c.want)
		}
	}
}
