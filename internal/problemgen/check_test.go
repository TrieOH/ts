package problemgen

import (
	"go/ast"
	"go/importer"
	"go/parser"
	"go/token"
	"go/types"
	"maps"
	"os"
	"path/filepath"
	"slices"
	"sort"
	"strings"
	"testing"

	"golang.org/x/tools/go/callgraph/cha"
	"golang.org/x/tools/go/callgraph/vta"
	"golang.org/x/tools/go/ssa"
	"golang.org/x/tools/go/ssa/ssautil"
)

const flowSource = `package p

import (
	"errors"
	"fmt"
)

var (
	ErrA = errors.New("a")
	ErrB = errors.New("b")
	ErrC = errors.New("c")
)

type WrapError struct{ Named error }

func (e *WrapError) Error() string { return e.Named.Error() }

func log(error) {}

func src(x bool) error {
	if x {
		return ErrA
	}
	return ErrC
}

// Logged only logs ErrA: the caller never sees it.
func Logged() error {
	log(ErrA)
	return nil
}

// Compared tests for ErrA and answers ErrB instead.
func Compared(x bool) error {
	err := src(x)
	if errors.Is(err, ErrA) {
		return ErrB
	}
	return err
}

func Wrapped() error { return fmt.Errorf("context: %w", ErrA) }

func Struct() error { return &WrapError{Named: ErrB} }

func run(fn func() error) error { return fn() }

// Captured sets an outer err from a closure, like a transaction does.
func Captured(x bool) error {
	var err error
	_ = run(func() error {
		err = src(x)
		return err
	})
	return err
}

// Handed returns what the closure it hands over returns.
func Handed() error {
	return run(func() error { return ErrC })
}
`

func buildFlow(t *testing.T, source string, db *dbModel) (*flow, *ssa.Package) {
	t.Helper()
	fset := token.NewFileSet()
	f, err := parser.ParseFile(fset, "p.go", source, parser.ParseComments)
	if err != nil {
		t.Fatal(err)
	}
	conf := &types.Config{Importer: importer.ForCompiler(fset, "source", nil)}
	pkg, _, err := ssautil.BuildPackage(conf, fset, types.NewPackage("p", "p"), []*ast.File{f}, ssa.InstantiateGenerics)
	if err != nil {
		t.Fatal(err)
	}
	prog := pkg.Prog
	cg := vta.CallGraph(ssautil.AllFunctions(prog), cha.CallGraph(prog))
	analyzed := func(fn *ssa.Function) bool { return fn.Pkg == pkg || (fn.Parent() != nil && fn.Parent().Pkg == pkg) }
	fl := newFlow(cg, analyzed, db)
	var roots []*ssa.Function
	for _, m := range pkg.Members {
		if fn, ok := m.(*ssa.Function); ok {
			roots = append(roots, fn)
		}
	}
	fl.solve(roots)
	return fl, pkg
}

func returned(t *testing.T, fl *flow, pkg *ssa.Package, name string) []string {
	t.Helper()
	fn := pkg.Func(name)
	out := make([]string, 0, len(fl.summaries[fn][0]))
	for _, a := range fl.summaries[fn][0] {
		out = append(out, a.key())
	}
	sort.Strings(out)
	return out
}

func TestFlow(t *testing.T) {
	fl, pkg := buildFlow(t, flowSource, &dbModel{})
	a, b, c := "var:p.ErrA", "var:p.ErrB", "var:p.ErrC"
	cases := map[string][]string{
		"Logged":   nil,
		"Compared": {b, c},
		"Wrapped":  {a},
		"Struct":   {"type:p.WrapError|" + b},
		"Captured": {a, c},
		"Handed":   {c},
	}
	for name, want := range cases {
		if got := returned(t, fl, pkg, name); !slices.Equal(got, want) {
			t.Errorf("%s returns %v, want %v", name, got, want)
		}
	}
}

// What a transaction's function returns is what WithTx does, like a query's
// own error.
func TestFlowThroughTheGeneratedDB(t *testing.T) {
	fl, pkg := buildFlow(t, `package p

import "errors"

var ErrA = errors.New("a")

type DB struct{}

func (d *DB) WithTx(fn func() error) error { return fn() }

func (d *DB) GetTodo() error { return nil }

func Handed(d *DB, x bool) error {
	return d.WithTx(func() error {
		if x {
			return ErrA
		}
		return d.GetTodo()
	})
}
`, &dbModel{sqlcPkg: "p", queries: map[string]query{"GetTodo": {}}})
	if got, want := returned(t, fl, pkg, "Handed"), []string{"query:GetTodo", "var:p.ErrA"}; !slices.Equal(got, want) {
		t.Errorf("Handed returns %v, want %v", got, want)
	}
}

func TestAnswer(t *testing.T) {
	rules := []rule{
		{id: "type:x.RevokedError", slugs: []string{"revoked-checkout"}},
		{id: "type:x.RevokedError", slugs: []string{"revoked"}, exclusive: true},
		{id: "var:x.ErrSlugTaken", slugs: []string{"slug-taken"}, exclusive: true},
		{id: "type:lib/database.NotFoundError", slugs: []string{"not-found"}, exclusive: true},
	}
	cases := []struct {
		alt  alt
		want []string
	}{
		{alt{"type:x.RevokedError"}, []string{"revoked-checkout", "revoked"}},
		// A violation reads as its named error before its class.
		{alt{"type:lib/database.NotFoundError", "var:x.ErrSlugTaken"}, []string{"slug-taken"}},
		{alt{"var:x.Unmapped"}, nil},
	}
	for _, c := range cases {
		if got := answer(rules, c.alt); !slices.Equal(got, c.want) {
			t.Errorf("answer(%v) = %v, want %v", c.alt, got, c.want)
		}
	}
}

func TestReadSchema(t *testing.T) {
	dir := t.TempDir()
	write := func(name, sql string) {
		err := os.WriteFile(filepath.Join(dir, name), []byte(sql), 0o600)
		if err != nil {
			t.Fatal(err)
		}
	}
	write("001_events.sql", `-- +goose Up
CREATE TABLE events (
    id UUID PRIMARY KEY,
    slug TEXT NOT NULL,
    token TEXT UNIQUE,
    status TEXT NOT NULL,
    CONSTRAINT chk_status CHECK (status IN ('draft',
        'active'))
);
CREATE UNIQUE INDEX idx_events_slug ON events (slug) WHERE deleted_at IS NULL;
-- +goose Down
DROP TABLE events;
`)
	write("002_members.sql", `-- +goose Up
CREATE TABLE members (
    event_id UUID NOT NULL REFERENCES events(id),
    actor_id UUID NOT NULL,
    UNIQUE (event_id, actor_id)
);
ALTER TABLE members ADD CONSTRAINT fk_actor FOREIGN KEY (actor_id) REFERENCES actors(id);
ALTER INDEX idx_events_slug RENAME TO idx_events_slug_unique;
`)
	schema, err := readSchema(dir)
	if err != nil {
		t.Fatal(err)
	}
	want := map[string]string{
		"chk_status":                    "events",
		"events_token_key":              "events",
		"idx_events_slug_unique":        "events",
		"members_event_id_fkey":         "members",
		"members_event_id_actor_id_key": "members",
		"fk_actor":                      "members",
	}
	for name, table := range want {
		c, ok := schema[name]
		if !ok || c.table != table {
			t.Errorf("%s = %+v, want on %s", name, c, table)
		}
	}
	if _, ok := schema["idx_events_slug"]; ok {
		t.Error("a renamed index keeps its old name")
	}
	if got := schema["members_event_id_fkey"].references; !slices.Equal(got, []string{"events"}) {
		t.Errorf("members_event_id_fkey references %v, want events", got)
	}
	if !strings.Contains(schema["chk_status"].text, "active") {
		t.Errorf("chk_status text = %q, want the whole check", schema["chk_status"].text)
	}
}

func TestViolations(t *testing.T) {
	m := &dbModel{guards: map[string][]guard{
		"events": {
			{named: "var:x.ErrSlugTaken", words: words("(slug) WHERE deleted_at IS NULL")},
			{named: "var:x.ErrBadStatus", words: words("CHECK (status IN ('draft'))")},
		},
		"keys": {{
			named: "var:x.ErrActiveTaken",
			words: words("(type, project_id) NULLS NOT DISTINCT WHERE status = 'active'"),
			only:  partialPredicate("(type, project_id) NULLS NOT DISTINCT WHERE status = 'active'"),
		}},
		"-events": {{named: "var:x.ErrEventInUse", words: words("FOREIGN KEY (event_id) REFERENCES events(id)")}},
	}}
	cases := []struct {
		q    query
		want []string
	}{
		{query{inserts: []string{"events"}}, []string{"var:x.ErrSlugTaken", "var:x.ErrBadStatus"}},
		// An update can only break what reads a column it sets.
		{query{updates: map[string][]string{"events": {"status"}}}, []string{"var:x.ErrBadStatus"}},
		{query{deletes: []string{"events"}}, []string{"var:x.ErrEventInUse"}},
		// A partial unique index: inserting can collide, and so can an
		// update setting the predicate column to its literal or to a value
		// the analysis can't read; setting it to another literal moves the
		// row out of the index.
		{query{inserts: []string{"keys"}}, []string{"var:x.ErrActiveTaken"}},
		{query{updates: map[string][]string{"keys": {"status"}}, sets: map[string]map[string]string{"keys": {"status": "active"}}}, []string{"var:x.ErrActiveTaken"}},
		{query{updates: map[string][]string{"keys": {"status"}}}, []string{"var:x.ErrActiveTaken"}},
		{query{updates: map[string][]string{"keys": {"status", "rotated_at"}}, sets: map[string]map[string]string{"keys": {"status": "retiring"}}}, nil},
	}
	for _, c := range cases {
		if got := m.violations(c.q, nil); !slices.Equal(got, c.want) {
			t.Errorf("violations(%+v) = %v, want %v", c.q, got, c.want)
		}
	}
}

func TestPartialPredicate(t *testing.T) {
	cases := []struct {
		text string
		want map[string]string
	}{
		{"(type, project_id) WHERE status = 'active'", map[string]string{"status": "active"}},
		{"(slug) WHERE deleted_at IS NULL", nil},
		{"(a) WHERE status = 'x' OR kind = 'y'", nil},
		{"(a)", nil},
		{"(a) WHERE status = 'x' AND kind = 'y'", map[string]string{"status": "x", "kind": "y"}},
	}
	for _, c := range cases {
		if got := partialPredicate(c.text); !maps.Equal(got, c.want) {
			t.Errorf("partialPredicate(%q) = %v, want %v", c.text, got, c.want)
		}
	}
	_, q, _ := parseQuery("-- name: Retire :one\nUPDATE crypto_keys SET status = 'retiring', rotated_at = @rotated_at WHERE id = @id")
	if got := q.sets["crypto_keys"]; !maps.Equal(got, map[string]string{"status": "retiring"}) {
		t.Errorf("sets = %v, want status=retiring", got)
	}
}
