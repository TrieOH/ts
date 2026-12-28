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
	"strconv"
	"strings"

	"github.com/TrieOH/ts/internal/jobgen"
	"github.com/TrieOH/ts/internal/layout"
)

// Job is a job ts add job declares in a feature.
type Job struct {
	Feature string
	Name    string // webhook.deliver, or deliver for <feature>.deliver
	With    string // delivery_id:uuid, what code queues it with
	Every   string // 24h, 6h: a schedule instead
	GiveUp  string // the function that runs when its retries end
}

// jobTypes are the short names --with takes; any other is a Go type.
var jobTypes = map[string]string{"uuid": "uuid.UUID", "string": "string", "int": "int", "int64": "int64"}

var (
	jobName   = regexp.MustCompile(`^[a-z][a-z0-9]*([._][a-z0-9]+)*$`)
	modelType = regexp.MustCompile(`^\*?(models\.)?[A-Z]\w*$`)
)

// AddJob writes a job's line in its feature's jobs.go, and the functions it
// runs, empty. It returns the job's full name.
func AddJob(root string, j Job) (string, error) {
	if !jobName.MatchString(j.Name) {
		return "", fmt.Errorf("job name %q: lowercase words joined by dots or underscores, like deliver or webhook.deliver", j.Name)
	}
	dir := filepath.Join(root, layout.FeaturesDir, j.Feature)
	if !exists(filepath.Join(dir, "operations.go")) {
		return "", fmt.Errorf("%s isn't a feature here (ts add feature %s)", j.Feature, j.Feature)
	}
	name := j.Name
	if !strings.Contains(name, ".") {
		name = j.Feature + "." + name
	}
	declared, err := jobgen.Read(root)
	if err != nil {
		return "", err
	}
	for _, d := range declared {
		if d.Name == name {
			return "", fmt.Errorf("%w: %s has a job called %s", ErrExists, d.Owner, name)
		}
	}
	module, err := layout.Module(root)
	if err != nil {
		return "", err
	}
	_, last, _ := strings.Cut(name, ".")
	entry, funcs, imports, err := jobSource(j, name, jobgen.Method(last), module)
	if err != nil {
		return "", err
	}
	path := filepath.Join(dir, "jobs.go")
	src, err := os.ReadFile(path) //nolint:gosec // the backend's own source
	if errors.Is(err, os.ErrNotExist) {
		pkg, err := packageName(filepath.Join(dir, "operations.go"))
		if err != nil {
			return "", err
		}
		src = []byte("package " + pkg + "\n\nimport \"" + KitModule + "/jobs\"\n\n// Jobs is what " + j.Feature + " does on its own.\nfunc (o *Operations) Jobs() jobs.List {\n\treturn jobs.List{\n\t}\n}\n")
	} else if err != nil {
		return "", err
	}
	out, err := insertJob(path, src, entry, funcs, imports)
	if err != nil {
		return "", err
	}
	return name, os.WriteFile(path, out, 0o644) //nolint:gosec // source, readable like the rest of the tree
}

func packageName(path string) (string, error) {
	f, err := parser.ParseFile(token.NewFileSet(), path, nil, parser.PackageClauseOnly)
	if err != nil {
		return "", err
	}
	return f.Name.Name, nil
}

// jobSource is the job's line in the list and its functions.
func jobSource(j Job, name, fn, module string) (entry, funcs string, imports []string, err error) {
	imports = []string{"context", "errors"}
	param := ""
	switch {
	case j.Every != "" && (j.With != "" || j.GiveUp != ""):
		return "", "", nil, errors.New("a job on a schedule is queued with nothing, and has no give-up: the next run is its retry")
	case j.Every == "24h":
		entry = fmt.Sprintf("jobs.Daily(%q, o.%s),", name, fn)
	case j.Every != "":
		hours, ok := strings.CutSuffix(j.Every, "h")
		if !ok || hours == "" || strings.Trim(hours, "0123456789") != "" {
			return "", "", nil, fmt.Errorf("--every %s: whole hours, like 6h", j.Every)
		}
		entry = fmt.Sprintf("jobs.Every(%s*time.Hour, %q, o.%s),", hours, name, fn)
		imports = append(imports, "time")
	default:
		arg, typ, ok := strings.Cut(j.With, ":")
		if !ok || arg == "" || typ == "" {
			return "", "", nil, errors.New("say what it's queued with, like --with delivery_id:uuid, or how often it runs, --daily or --every 6h")
		}
		switch t, short := jobTypes[typ]; {
		case short:
			typ = t
		case modelType.MatchString(typ):
			if !strings.Contains(typ, "models.") {
				typ = strings.Replace("models."+typ, "models.*", "*models.", 1)
			}
			imports = append(imports, module+"/models")
		default:
			return "", "", nil, fmt.Errorf("--with %s: uuid, string, int, int64 or a type of models", j.With)
		}
		if typ == "uuid.UUID" {
			imports = append(imports, "uuid")
		}
		param = ", " + lowerCamel(arg) + " " + typ
		entry = fmt.Sprintf("jobs.On(%q, o.%s", name, fn)
		if j.GiveUp != "" {
			entry += ", jobs.GiveUp(o." + jobgen.Method(j.GiveUp) + ")"
		}
		entry += "),"
	}
	stub := func(name, doc string) string {
		return fmt.Sprintf("\n// %s %s. It may run twice, so running it again has to be harmless.\nfunc (o *Operations) %s(ctx context.Context%s) error {\n\treturn jobs.Permanent(errors.New(\"%s isn't written yet\"))\n}\n", name, doc, name, param, name)
	}
	funcs = stub(fn, "is the job "+name)
	if j.GiveUp != "" {
		funcs += stub(jobgen.Method(j.GiveUp), "runs once the retries of "+name+" end")
	}
	return entry, funcs, imports, nil
}

func lowerCamel(s string) string {
	words := strings.Split(s, "_")
	for i, w := range words {
		switch {
		case i == 0 || w == "":
		case w == "id" || w == "url":
			words[i] = strings.ToUpper(w)
		default:
			words[i] = strings.ToUpper(w[:1]) + w[1:]
		}
	}
	return strings.Join(words, "")
}

// insertJob puts entry at the end of the file's list, and funcs at its end.
func insertJob(path string, src []byte, entry, funcs string, imports []string) ([]byte, error) {
	fset := token.NewFileSet()
	file, err := parser.ParseFile(fset, path, src, parser.ParseComments)
	if err != nil {
		return nil, err
	}
	var list *ast.CompositeLit
	ast.Inspect(file, func(n ast.Node) bool {
		if lit, ok := n.(*ast.CompositeLit); ok && list == nil && isSel(lit.Type, "jobs", "List") {
			list = lit
		}
		return list == nil
	})
	if list == nil {
		return nil, fmt.Errorf("%w: %s has no jobs.List{...} to add to: add %s", ErrWireByHand, path, entry)
	}
	at := fset.Position(list.Rbrace).Offset
	head := bytes.TrimRight(src[:at], " \t\n")
	if len(list.Elts) > 0 && !bytes.HasSuffix(head, []byte(",")) {
		head = append(slices.Clip(head), ',')
	}
	edited := string(head) + "\n" + entry + "\n" + string(src[at:]) + funcs
	out, err := regroupImports(path, edited, imports)
	if err != nil {
		return nil, fmt.Errorf("%s with the job: %w", path, err)
	}
	return out, nil
}

// regroupImports adds imports to the source, and writes them all as one block:
// the standard library and the module's own, then the rest.
func regroupImports(path, src string, more []string) ([]byte, error) {
	fset := token.NewFileSet()
	file, err := parser.ParseFile(fset, path, src, parser.ParseComments)
	if err != nil {
		return nil, err
	}
	lines := map[bool][]string{} // whether the path has a domain → the lines
	add := func(name, path string) {
		line := "\t" + strconv.Quote(path)
		if name != "" {
			line = "\t" + name + " " + strconv.Quote(path)
		}
		domain := strings.Contains(strings.Split(path, "/")[0], ".")
		if !slices.Contains(lines[domain], line) {
			lines[domain] = append(lines[domain], line)
		}
	}
	start, end := len(src), 0
	for _, d := range file.Decls {
		gd, ok := d.(*ast.GenDecl)
		if !ok || gd.Tok != token.IMPORT {
			continue
		}
		start, end = min(start, fset.Position(gd.Pos()).Offset), max(end, fset.Position(gd.End()).Offset)
		for _, spec := range gd.Specs {
			imp := spec.(*ast.ImportSpec)
			p, err := strconv.Unquote(imp.Path.Value)
			if err != nil {
				return nil, err
			}
			name := ""
			if imp.Name != nil {
				name = imp.Name.Name
			}
			add(name, p)
		}
	}
	if end == 0 {
		return nil, errors.New("no imports")
	}
	for _, p := range more {
		add("", p)
	}
	var groups []string
	for _, domain := range []bool{false, true} {
		if len(lines[domain]) > 0 {
			slices.Sort(lines[domain])
			groups = append(groups, strings.Join(lines[domain], "\n"))
		}
	}
	return format.Source([]byte(src[:start] + "import (\n" + strings.Join(groups, "\n\n") + "\n)" + src[end:]))
}
