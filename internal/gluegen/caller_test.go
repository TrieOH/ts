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
	"time"

	"golang.org/x/tools/go/packages"

	"github.com/TrieOH/ts/internal/queries"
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

func newGen(srcs ...*source) *gen {
	feature := &packages.Package{Types: types.NewPackage("todo/internal/features/todos", "todos")}
	return &gen{w: &world{module: "todo"}, fp: &featPkg{pkg: feature}, srcs: srcs, imps: map[string]string{}}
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

	g := newGen()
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
		_, err := newGen().caller(tc.typ, tc.secured)
		if err == nil || !strings.Contains(err.Error(), tc.want) {
			t.Errorf("%s: err = %v, want %q", name, err, tc.want)
		}
	}
}

func TestCacheTags(t *testing.T) {
	models := checked(t, "todo/models", "package models\n\ntype Todo struct {\n\tID int\n\tListID [16]byte\n\tOwner *string\n\tDone bool\n}\n")
	result := types.NewPointer(typeOf(t, models, "Todo"))
	request := &source{expr: "req.TodoId", name: "TodoId", typ: types.Typ[types.Int]}

	g := newGen(request)
	got, err := g.cache("Purge", []string{"Todos", "Todo(todo_id)", "List(res.list_id)", `Doc(todo_id, "terms", res.owner)`}, result)
	if err != nil {
		t.Fatal(err)
	}
	if want := "httpcache.Purge(ctx, cachetags.Todos, cachetags.Todo(req.TodoId), cachetags.List(res.ListID), cachetags.Doc(req.TodoId, \"terms\", res.Owner))\n"; got != want {
		t.Errorf("cache = %q, want %q", got, want)
	}
	if g.imps[httpcachePkg] != "httpcache" || g.imps["todo/gen/cachetags"] != "cachetags" {
		t.Errorf("imports = %v, want httpcache and the names", g.imps)
	}
	none, err := g.cache("Tag", nil, result)
	if err != nil || none != "" {
		t.Errorf("no entries: %q (%v), want nothing", none, err)
	}

	for entry, want := range map[string]string{
		"Todo(owner_id)": "neither the request nor the result has a owner_id",
		"Todo(res.done)": "done is a bool, and Todo takes an id, a number or a word",
		"Todo(a b)":      "neither an input, a res.field nor a word",
		"Pair(todo_id":   "in quotes when it has a comma",
		"todo:1":         "write it as Name",
	} {
		_, err := newGen(request).cache("Tag", []string{entry}, result)
		if err == nil || !strings.Contains(err.Error(), want) {
			t.Errorf("%s: err = %v, want %q", entry, err, want)
		}
	}
}

// The names come from the specs alone, because the features that use them
// can't build before they exist.
func TestCacheNames(t *testing.T) {
	feats := []feat{
		{name: "todos", ops: []operation{
			{id: "listTodos", tags: []string{"Todos"}},
			{id: "getTodo", tags: []string{"Todo(res.id)", `Doc(list_id, "terms")`}},
			{id: "editTodo", purges: []string{"Todo(todo_id)", "Todos", "Doc(list_id, kind)"}},
		}},
	}
	names, err := cacheNames(feats, nil)
	if err != nil {
		t.Fatal(err)
	}
	src, err := namesSource(names)
	if err != nil {
		t.Fatal(err)
	}
	for _, want := range []string{
		`Todos = "todos"`,
		`func Todo[A httpcache.Key](todoID A) string { return httpcache.Name("todo", todoID) }`,
		`func Doc[A, B httpcache.Key](listID A, kind B) string { return httpcache.Name("doc", listID, kind) }`,
	} {
		if !strings.Contains(string(src), want) {
			t.Errorf("the names lack %q:\n%s", want, src)
		}
	}

	feats[0].ops = append(feats[0].ops, operation{id: "dropTodo", purges: []string{"Todo(list_id, todo_id)"}})
	_, err = cacheNames(feats, nil)
	if err == nil || !strings.Contains(err.Error(), "todos.DropTodo") || !strings.Contains(err.Error(), "2 things here and 1 elsewhere") {
		t.Errorf("one name about two things: err = %v", err)
	}
}

// A purge that no read has clears nothing. A read may say what it holds in its
// operation; saying it in a purge doesn't count.
func TestCheckNames(t *testing.T) {
	const src = `package todos

func list(ctx any) {
	tag(ctx, cachetags.Held)
	httpcache.Purge(ctx, cachetags.OnlyPurged)
}
`
	fset := token.NewFileSet()
	file, err := parser.ParseFile(fset, "operations.go", src, 0)
	if err != nil {
		t.Fatal(err)
	}
	w := &world{fset: fset, pkgs: map[string]*packages.Package{"todos": {Syntax: []*ast.File{file}}}}
	feats := []feat{{name: "todos", ops: []operation{
		{id: "getTodo", tags: []string{"Todo(todo_id)"}},
		{id: "editTodo", purges: []string{"Todo(todo_id)", "Held"}},
	}}}
	err = w.checkNames(feats, nil)
	if err != nil {
		t.Fatal(err)
	}
	feats[0].ops = append(feats[0].ops, operation{id: "dropTodo", purges: []string{"Tood(todo_id)", "OnlyPurged"}})
	err = w.checkNames(feats, nil)
	if err == nil || !strings.Contains(err.Error(), "todos.DropTodo purges OnlyPurged, and nothing holds it\n  todos.DropTodo purges Tood,") {
		t.Errorf("err = %v, want both purges that clear nothing", err)
	}

	// A query's result counts the same: it holds its name, and needs something
	// that purges it, a query, a route or an operation.
	feats[0].ops = []operation{{id: "editTodo", purges: []string{"Todo(todo_id)"}}}
	kept := func(name string) queries.Query {
		return queries.Query{Name: "Get" + name, Kind: "one", About: name, Cache: time.Minute}
	}
	err = w.checkNames(feats, []queries.Query{kept("Todo"), kept("OnlyPurged"), kept("Count"), {Name: "AddTodo", Purges: []string{"Count"}}, {Name: "GetClock", Cache: time.Minute}})
	if err != nil {
		t.Errorf("each is purged, or only expires: %v", err)
	}
	err = w.checkNames(feats, []queries.Query{kept("Todo"), kept("Stale")})
	if err == nil || !strings.Contains(err.Error(), "(GetStale) is kept as Stale, and nothing purges it") {
		t.Errorf("err = %v, want the result that stays wrong", err)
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
	g := newGen(path, title)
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
