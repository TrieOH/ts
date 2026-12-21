package scaffold

import (
	"bytes"
	"errors"
	"fmt"
	"go/ast"
	"go/format"
	"go/parser"
	"go/token"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strings"

	"golang.org/x/tools/go/ast/astutil"
	"golang.org/x/tools/imports"

	"github.com/TrieOH/ts/internal/layout"
)

// The kinds of query, sqlc's annotations.
const (
	QueryOne  = "one"
	QueryMany = "many"
	QueryExec = "exec"
)

const wireMarker = layout.WireMarker

// Query is a query ts add query writes: its skeleton, the port method and
// a repo method that waits for it.
type Query struct {
	Feature string
	Name    string // GetTodo, ListTodos, CreateTodo…
	Kind    string // one, many or exec; empty: from the name
	Table   string // target table; empty: inferred from Name against migrations, else Feature
}

var queryName = regexp.MustCompile(`^[A-Z][A-Za-z0-9]*$`)

// CheckQueryName says what's wrong with a query name, or nil.
func CheckQueryName(name string) error {
	if !queryName.MatchString(name) {
		return fmt.Errorf("query name %q: a Go name, like GetTodo or ListTodos", name)
	}
	return nil
}

// QueryVerb is what a query's name starts with: get, list, create, update,
// delete, or "" for any other.
func QueryVerb(name string) string {
	for _, v := range []string{"Get", "List", "Create", "Update", "Delete"} {
		if strings.HasPrefix(name, v) && len(name) > len(v) {
			return strings.ToLower(v)
		}
	}
	return ""
}

// DefaultQueryKind is the kind a query's name suggests.
func DefaultQueryKind(name string) string {
	switch QueryVerb(name) {
	case "list":
		return QueryMany
	case "delete", "":
		return QueryExec
	}
	return QueryOne
}

// FeatureTable reports whether the feature's migrations create its table,
// the one a query skeleton reads (sqlc refuses a query on a table it
// doesn't know).
func FeatureTable(root, feature string) bool {
	return HasTable(root, feature)
}

var createTableRe = regexp.MustCompile(`(?i)\bCREATE\s+TABLE\s+(?:IF\s+NOT\s+EXISTS\s+)?"?([a-z_][a-z0-9_]*)"?\s*\(`)

// MigrationTables returns all table names created in db/migrations/*.sql.
func MigrationTables(root string) []string {
	files, _ := filepath.Glob(filepath.Join(root, layout.MigrationsDir, "*.sql"))
	seen := map[string]bool{}
	var out []string
	for _, f := range files {
		src, err := os.ReadFile(f) //nolint:gosec // the backend's own migrations
		if err != nil {
			continue
		}
		up, _, _ := strings.Cut(string(src), "-- +goose Down")
		for _, m := range createTableRe.FindAllStringSubmatch(up, -1) {
			t := strings.ToLower(m[1])
			if !seen[t] {
				seen[t] = true
				out = append(out, t)
			}
		}
	}
	return out
}

// HasTable reports whether db/migrations/*.sql creates table.
func HasTable(root, table string) bool {
	return slices.Contains(MigrationTables(root), strings.ToLower(table))
}

// ResolveQueryTable picks the SQL table for q: q.Table if set, otherwise a
// migration table matching the noun in q.Name (e.g. ListEnvironments ->
// environments), falling back to q.Feature.
func ResolveQueryTable(root string, q Query) string {
	if q.Table != "" {
		return q.Table
	}
	tables := MigrationTables(root)
	if len(tables) == 0 {
		return q.Feature
	}
	noun := q.Name
	if v := QueryVerb(q.Name); v != "" {
		noun = q.Name[len(v):]
	}
	snake := toSnake(noun)
	candidates := []string{snake, snake + "s", snake + "es"}
	if strings.HasSuffix(snake, "y") && len(snake) > 1 {
		candidates = append(candidates, snake[:len(snake)-1]+"ies")
	}
	for _, c := range candidates {
		if slices.Contains(tables, c) {
			return c
		}
	}
	return q.Feature
}

func toSnake(s string) string {
	var b strings.Builder
	for i, r := range s {
		if r >= 'A' && r <= 'Z' {
			if i > 0 {
				b.WriteByte('_')
			}
			b.WriteRune(r + ('a' - 'A'))
		} else {
			b.WriteRune(r)
		}
	}
	return b.String()
}

// HasQuery reports whether db/queries/<feature>.sql already declares name.
func HasQuery(root, feature, name string) bool {
	if root == "" || feature == "" || name == "" {
		return false
	}
	src, err := os.ReadFile(filepath.Join(root, layout.QueriesDir, feature+".sql")) //nolint:gosec // the backend's own queries
	if err != nil {
		return false
	}
	return regexp.MustCompile(`(?m)^-- name:\s+` + regexp.QuoteMeta(name) + `\b`).Match(src)
}

// HasPortMethod reports whether ports/<feature>.go already declares method name.
func HasPortMethod(root, feature, name string) bool {
	if root == "" || feature == "" || name == "" {
		return false
	}
	path := filepath.Join(root, "ports", feature+".go")
	file, err := parser.ParseFile(token.NewFileSet(), path, nil, 0)
	if err != nil {
		return false
	}
	found := false
	ast.Inspect(file, func(n ast.Node) bool {
		it, ok := n.(*ast.InterfaceType)
		if !ok || it.Methods == nil {
			return true
		}
		for _, m := range it.Methods.List {
			for _, id := range m.Names {
				if id.Name == name {
					found = true
					return false
				}
			}
		}
		return true
	})
	return found
}

// hasRepoMethod reports whether repoPath already declares (*Repo).name.
func hasRepoMethod(repoPath, name string) bool {
	file, err := parser.ParseFile(token.NewFileSet(), repoPath, nil, 0)
	if err != nil {
		return false
	}
	for _, d := range file.Decls {
		fn, ok := d.(*ast.FuncDecl)
		if ok && fn.Recv != nil && fn.Name.Name == name {
			return true
		}
	}
	return false
}

// WireExistingQuery adds the port method and waiting repo stub for a query
// already declared in db/queries/<feature>.sql, skipping whichever already
// exists. It returns the files it changed.
func WireExistingQuery(root string, q Query) ([]string, error) {
	err := CheckQueryName(q.Name)
	if err != nil {
		return nil, err
	}
	db, err := layout.HasDB(root)
	if err != nil {
		return nil, err
	}
	if !db {
		return nil, errors.New("the db part is off: this backend has no " + layout.DBDir + "/ (ts add db)")
	}
	if q.Kind == "" {
		q.Kind = DefaultQueryKind(q.Name)
	}
	if !slices.Contains([]string{QueryOne, QueryMany, QueryExec}, q.Kind) {
		return nil, fmt.Errorf("query kind %q: one, many or exec", q.Kind)
	}
	module, err := layout.Module(root)
	if err != nil {
		return nil, err
	}
	d := buildFeatureData(q.Feature, module, true, false)
	ports := filepath.Join(root, "ports", q.Feature+".go")
	repo := filepath.Join(root, layout.FeaturesDir, q.Feature, "repo.go")
	for _, p := range []string{ports, repo} {
		if !exists(p) {
			return nil, fmt.Errorf("%s doesn't exist: is %s a feature with the db part?", relTo(root, p), q.Feature)
		}
	}
	table := ResolveQueryTable(root, q)
	modelType := d.Type
	if table != q.Feature {
		modelType = ModelType(table)
	}
	sig := portSignature(q, modelType)
	var changed []string
	if !HasPortMethod(root, q.Feature, q.Name) {
		err = addPortMethod(ports, d.Type+"Repo", q.Name+sig, module)
		if err != nil {
			return nil, err
		}
		changed = append(changed, relTo(root, ports))
	}
	if !hasRepoMethod(repo, q.Name) {
		err = addRepoStub(repo, q.Name, sig, module)
		if err != nil {
			return nil, err
		}
		changed = append(changed, relTo(root, repo))
	}
	return changed, nil
}

// AddQuery writes q's skeleton at the end of db/queries/<feature>.sql (at
// column 1, with @name params), the port method in ports/<feature>.go and a
// repo method that answers 501 until ts gen --fix wires it to the query.
// It returns the files it changed.
func AddQuery(root string, q Query) ([]string, error) {
	err := CheckQueryName(q.Name)
	if err != nil {
		return nil, err
	}
	db, err := layout.HasDB(root)
	if err != nil {
		return nil, err
	}
	if !db {
		return nil, errors.New("the db part is off: this backend has no " + layout.DBDir + "/ (ts add db)")
	}
	if q.Kind == "" {
		q.Kind = DefaultQueryKind(q.Name)
	}
	if !slices.Contains([]string{QueryOne, QueryMany, QueryExec}, q.Kind) {
		return nil, fmt.Errorf("query kind %q: one, many or exec", q.Kind)
	}
	module, err := layout.Module(root)
	if err != nil {
		return nil, err
	}
	d := buildFeatureData(q.Feature, module, true, false)
	queries := filepath.Join(root, layout.QueriesDir, q.Feature+".sql")
	ports := filepath.Join(root, "ports", q.Feature+".go")
	repo := filepath.Join(root, layout.FeaturesDir, q.Feature, "repo.go")
	for _, p := range []string{queries, ports, repo} {
		if !exists(p) {
			return nil, fmt.Errorf("%s doesn't exist: is %s a feature with the db part?", relTo(root, p), q.Feature)
		}
	}
	src, err := os.ReadFile(queries) //nolint:gosec // the backend's own queries
	if err != nil {
		return nil, err
	}
	if regexp.MustCompile(`(?m)^-- name: ` + q.Name + `\b`).Match(src) {
		return nil, fmt.Errorf("%w: %s already declares %s", ErrExists, relTo(root, queries), q.Name)
	}
	table := ResolveQueryTable(root, q)
	modelType := d.Type
	if table != q.Feature {
		modelType = ModelType(table)
	}
	sig := portSignature(q, modelType)
	src = append(bytes.TrimRight(src, "\n"), []byte("\n\n"+querySkeleton(q, table))...)
	err = os.WriteFile(queries, src, 0o644) //nolint:gosec // source, readable like the rest of the tree
	if err != nil {
		return nil, err
	}
	err = addPortMethod(ports, d.Type+"Repo", q.Name+sig, module)
	if err != nil {
		return nil, err
	}
	err = addRepoStub(repo, q.Name, sig, module)
	if err != nil {
		return nil, err
	}
	return []string{relTo(root, queries), relTo(root, ports), relTo(root, repo)}, nil
}

// querySkeleton is q's annotated query: SQL that sqlc accepts as is, with
// a TODO where the columns go.
func querySkeleton(q Query, table string) string {
	head := "-- name: " + q.Name + " :" + q.Kind + "\n"
	switch QueryVerb(q.Name) {
	case "get":
		return head + "SELECT * FROM " + table + " WHERE id = @id;\n"
	case "list":
		return head + "SELECT * FROM " + table + " ORDER BY id;\n"
	case "create":
		return "-- TODO: name the columns and their @params: INSERT INTO " + table + " (title) VALUES (@title)\n" + head + "INSERT INTO " + table + " DEFAULT VALUES\nRETURNING *;\n"
	case "update":
		return "-- TODO: set the columns from their @params: SET title = @title\n" + head + "UPDATE " + table + " SET id = id\nWHERE id = @id\nRETURNING *;\n"
	case "delete":
		return head + "DELETE FROM " + table + " WHERE id = @id;\n"
	}
	if q.Kind == QueryMany {
		return head + "SELECT * FROM " + table + ";\n"
	}
	if q.Kind == QueryOne {
		return head + "SELECT * FROM " + table + " LIMIT 1;\n"
	}
	return "-- TODO: the statement\n" + head + "SELECT 1;\n"
}

// portSignature is the port method's parameters and results, in model
// types only (never sqlc's): what the query takes and gives, as the
// operation sees it.
func portSignature(q Query, modelType string) string {
	model := "models." + modelType
	switch QueryVerb(q.Name) {
	case "get":
		return "(ctx context.Context, id uuid.UUID) (*" + model + ", error)"
	case "list":
		return "(ctx context.Context) ([]" + model + ", error)"
	case "create":
		return "(ctx context.Context, in " + model + ") (*" + model + ", error)"
	case "update":
		return "(ctx context.Context, id uuid.UUID, in " + model + ") (*" + model + ", error)"
	case "delete":
		return "(ctx context.Context, id uuid.UUID) error"
	}
	switch q.Kind {
	case QueryMany:
		return "(ctx context.Context) ([]" + model + ", error)"
	case QueryOne:
		return "(ctx context.Context) (*" + model + ", error)"
	}
	return "(ctx context.Context) error"
}

// addPortMethod adds method (name and signature) to the interface iface
// in the ports file.
func addPortMethod(path, iface, method, module string) error {
	src, err := os.ReadFile(path) //nolint:gosec // the backend's own port
	if err != nil {
		return err
	}
	fset := token.NewFileSet()
	file, err := parser.ParseFile(fset, path, src, parser.ParseComments)
	if err != nil {
		return err
	}
	var it *ast.InterfaceType
	ast.Inspect(file, func(n ast.Node) bool {
		ts, ok := n.(*ast.TypeSpec)
		if ok && ts.Name.Name == iface {
			it, _ = ts.Type.(*ast.InterfaceType)
		}
		return it == nil
	})
	if it == nil {
		return fmt.Errorf("%s: no interface %s to add %s to", path, iface, method)
	}
	at := fset.Position(it.Methods.Closing).Offset
	add := "\t" + method + "\n"
	if at == 0 || src[at-1] != '\n' {
		add = "\n" + add
	}
	out := slices.Concat(src[:at], []byte(add), src[at:])
	return writeGo(path, out, []string{"context", "uuid", module + "/models"})
}

// addRepoStub appends the repo method that waits for the query.
func addRepoStub(path, name, sig, module string) error {
	src, err := os.ReadFile(path) //nolint:gosec // the backend's own repo
	if err != nil {
		return err
	}
	zero := "nil, "
	if strings.HasSuffix(sig, ") error") {
		zero = ""
	}
	stub := fmt.Sprintf("\n// %s runs the %s query.\nfunc (r *Repo) %s%s {\n\treturn %sfmt.Errorf(\"repo.%s: %%w\", httpserver.ErrNotImplemented) %s\n}\n", name, name, name, sig, zero, name, wireMarker)
	return writeGo(path, append(bytes.TrimRight(src, "\n"), []byte("\n"+stub)...), []string{"context", "fmt", "uuid", module + "/models", "github.com/TrieOH/ts/kit/httpserver"})
}

// writeGo adds the imports src may use, drops the unused ones, formats it
// and writes it.
func writeGo(path string, src []byte, maybe []string) error {
	fset := token.NewFileSet()
	file, err := parser.ParseFile(fset, path, src, parser.ParseComments)
	if err != nil {
		return fmt.Errorf("%s: %w\n%s", path, err, src)
	}
	for _, p := range maybe {
		if usesPackage(file, filepath.Base(p)) {
			astutil.AddImport(fset, file, p)
		}
	}
	var b bytes.Buffer
	err = format.Node(&b, fset, file)
	if err != nil {
		return err
	}
	out, err := imports.Process(path, b.Bytes(), nil)
	if err != nil {
		return err
	}
	return os.WriteFile(path, out, 0o644) //nolint:gosec // source, readable like the rest of the tree
}

// relTo is path relative to root, or path when it isn't below it.
func relTo(root, path string) string {
	r, err := filepath.Rel(root, path)
	if err == nil && !strings.HasPrefix(r, "..") {
		return r
	}
	return path
}

// usesPackage reports whether file refers to name.X anywhere.
func usesPackage(file *ast.File, name string) bool {
	used := false
	ast.Inspect(file, func(n ast.Node) bool {
		sel, ok := n.(*ast.SelectorExpr)
		if ok {
			id, ok := sel.X.(*ast.Ident)
			if ok && id.Name == name {
				used = true
			}
		}
		return !used
	})
	return used
}
