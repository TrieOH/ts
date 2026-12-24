package gluegen

import (
	"go/ast"
	"go/importer"
	"go/parser"
	"go/token"
	"go/types"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"golang.org/x/tools/go/packages"
)

// checked is a package type-checked from its source.
func checked(t *testing.T, path, src string) *types.Package {
	t.Helper()
	fset := token.NewFileSet()
	file, err := parser.ParseFile(fset, path+".go", src, 0)
	if err != nil {
		t.Fatal(err)
	}
	cfg := types.Config{Importer: importer.ForCompiler(fset, "source", nil)}
	pkg, err := cfg.Check(path, fset, []*ast.File{file}, nil)
	if err != nil {
		t.Fatal(err)
	}
	return pkg
}

func typeOf(t *testing.T, p *types.Package, name string) types.Type { //nolint:ireturn // go/types' own
	t.Helper()
	obj := p.Scope().Lookup(name)
	if obj == nil {
		t.Fatalf("%s has no %s", p.Path(), name)
	}
	return obj.Type()
}

func newGen(cachetags *types.Package, srcs ...*source) *gen {
	feature := &packages.Package{Types: types.NewPackage("todo/internal/features/todos", "todos")}
	return &gen{w: &world{cachetags: cachetags}, fp: &featPkg{pkg: feature}, srcs: srcs, imps: map[string]string{}}
}

const identities = `package idx

import "context"

type Identity struct{}
type Bare struct{}
type Twice struct{}

func RequireIdentity(ctx context.Context) (*Identity, error) { return nil, nil }
func FromToken(ctx context.Context, token string) (*Identity, error) { return nil, nil }
func One(ctx context.Context) (Twice, error) { return Twice{}, nil }
func Two(ctx context.Context) (Twice, error) { return Twice{}, nil }
`

// TestCaller pins how the handler finds who is calling: with the one function
// of the identity's own package that reads it from the context, whoever made
// that identity.
func TestCaller(t *testing.T) {
	idx := checked(t, "example.com/idx", identities)
	identity := types.NewPointer(typeOf(t, idx, "Identity"))

	g := newGen(nil)
	got, err := g.caller(identity, true)
	if err != nil || got != "idx.RequireIdentity(ctx)" {
		t.Fatalf("caller = %q (%v), want idx.RequireIdentity(ctx)", got, err)
	}
	if g.imps["example.com/idx"] != "idx" {
		t.Errorf("imports = %v, want the identity's package", g.imps)
	}

	for name, tc := range map[string]struct {
		typ     types.Type
		secured bool
		want    string
	}{
		"a public route":       {identity, false, "its security lets anyone call it"},
		"only an ID":           {types.Typ[types.String], true, "take the whole identity"},
		"nothing reads it":     {typeOf(t, idx, "Bare"), true, "has no func(context.Context) (idx.Bare, error)"},
		"two ways to read it":  {typeOf(t, idx, "Twice"), true, "several ways to read the caller: One, Two"},
		"a value, not pointer": {typeOf(t, idx, "Identity"), true, "has no func"},
	} {
		_, err := newGen(nil).caller(tc.typ, tc.secured)
		if err == nil || !strings.Contains(err.Error(), tc.want) {
			t.Errorf("%s: err = %v, want %q", name, err, tc.want)
		}
	}
}

const tags = `package cachetags

const Todos = "todos"

func Todo(id int) string { return "" }
func Pair(a, b int) string { return "" }
`

func TestCacheTags(t *testing.T) {
	pkg := checked(t, "todo/internal/cachetags", tags)
	models := checked(t, "todo/models", "package models\n\ntype Todo struct {\n\tID int\n\tListID int\n\tTitle string\n}\n")
	result := types.NewPointer(typeOf(t, models, "Todo"))
	request := &source{expr: "req.TodoId", name: "TodoId", typ: types.Typ[types.Int]}

	g := newGen(pkg, request)
	got, err := g.cache("Purge", []string{"Todos", "Todo(todo_id)", "Todo(res.list_id)", "Pair(todo_id, res.id)"}, result)
	if err != nil {
		t.Fatal(err)
	}
	if want := "httpcache.Purge(ctx, cachetags.Todos, cachetags.Todo(req.TodoId), cachetags.Todo(res.ListID), cachetags.Pair(req.TodoId, res.ID))\n"; got != want {
		t.Errorf("cache = %q, want %q", got, want)
	}
	if g.imps[httpcachePkg] != "httpcache" {
		t.Errorf("imports = %v, want httpcache", g.imps)
	}
	none, err := g.cache("Tag", nil, result)
	if err != nil || none != "" {
		t.Errorf("no entries: %q (%v), want nothing", none, err)
	}

	for entry, want := range map[string]string{
		"Nope":            "has no Nope",
		"Todo":            "takes 1 arguments, and this gives it 0",
		"Todos(todo_id)":  "takes no argument",
		"Todo(owner_id)":  "neither the request nor the result has a owner_id",
		"Todo(res.title)": "title is a string, and Todo takes a int",
		"Pair(todo_id)":   "takes 2 arguments, and this gives it 1",
		"Todo(a b)":       "neither an input nor a res.field",
		"Pair(todo_id":    "in quotes when it has a comma",
		"todo:1":          "write it as Name",
	} {
		_, err := newGen(pkg, request).cache("Tag", []string{entry}, result)
		if err == nil || !strings.Contains(err.Error(), want) {
			t.Errorf("%s: err = %v, want %q", entry, err, want)
		}
	}
	_, err = newGen(nil).cache("Tag", []string{"Todos"}, result)
	if err == nil || !strings.Contains(err.Error(), "internal/cachetags") {
		t.Errorf("without the package: err = %v", err)
	}
}

func TestReadFeaturesReadsHooksAndSecurity(t *testing.T) {
	root := t.TempDir()
	writeFile(t, root, "api-spec.yml", "openapi: 3.1.0\nsecurity:\n  - bearerAuth: []\npaths: {}\n")
	writeFile(t, root, "internal/features/todos/spec.yml", `paths:
  /todos:
    get:
      operationId: listTodos
      security: []
      x-cache-tags: [Todos]
    post:
      operationId: createTodo
      x-cache-purge: [Todos, Todo(res.id)]
`)
	feats, err := readFeatures(root)
	if err != nil || len(feats) != 1 || len(feats[0].ops) != 2 {
		t.Fatalf("features = %+v (%v)", feats, err)
	}
	create, list := feats[0].ops[0], feats[0].ops[1]
	if !create.secured || !slices.Equal(create.purges, []string{"Todos", "Todo(res.id)"}) {
		t.Errorf("createTodo = %+v, want the default security and its purges", create)
	}
	if list.secured || !slices.Equal(list.tags, []string{"Todos"}) {
		t.Errorf("listTodos = %+v, want it public, with its tags", list)
	}
}

func writeFile(t *testing.T, root, name, src string) {
	t.Helper()
	path := filepath.Join(root, name)
	err := os.MkdirAll(filepath.Dir(path), 0o750)
	if err != nil {
		t.Fatal(err)
	}
	err = os.WriteFile(path, []byte(src), 0o600)
	if err != nil {
		t.Fatal(err)
	}
}

// TestBodyFieldsFromPath pins how a body that is the operation's input gets
// what no client sends: from the path, by name, and never from the body.
func TestBodyFieldsFromPath(t *testing.T) {
	pkg := checked(t, "models", `package models

type Input struct {
	ListID int    `+"`json:\"-\"`"+`
	Other  int    `+"`json:\"-\"`"+`
	Title  string `+"`json:\"title\"`"+`
}

func Create(ctx int, in Input) {}
`)
	input := typeOf(t, pkg, "Input")
	path := &source{expr: "req.ListId", name: "ListId", typ: types.Typ[types.Int]}
	title := &source{expr: "req.Body.Title", name: "Title", typ: types.Typ[types.String]}
	g := newGen(nil, path, title)
	g.whole = &source{expr: "*req.Body", typ: input}

	args, _, err := g.args(typeOf(t, pkg, "Create").(*types.Signature), false)
	if err != nil {
		t.Fatal(err)
	}
	if !slices.Equal(args, []string{"ctx", "*req.Body"}) {
		t.Errorf("args = %v", args)
	}
	if !slices.Equal(g.pre, []string{"req.Body.ListID = req.ListId"}) {
		t.Errorf("before the call = %v", g.pre)
	}
	if !path.used || !title.used {
		t.Error("an input of the request counts as not passed")
	}
}
