package contract

import (
	"errors"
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
		"~ Todo.state enum: done, open → closed, done",
		"~ Todo.title maxLength: 100 → 200",
		"~ Todo required: id, title → title",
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
	write("models/todo.go", "package models\n\ntype Todo struct {\n\tTitle *string `json:\"name\"`\n}\n")
	got, err = Against(t.Context(), root, "main")
	if err != nil {
		t.Fatal(err)
	}
	if want := []string{"+ Todo.name", "- Todo.title", "~ Todo required: title → name"}; !slices.Equal(got, want) {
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
