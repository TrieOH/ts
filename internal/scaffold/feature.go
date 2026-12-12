package scaffold

import (
	"bytes"
	"embed"
	"errors"
	"fmt"
	"go/format"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"text/template"

	"github.com/TrieOH/ts/internal/layout"
)

//go:embed templates
var templates embed.FS

var featureName = regexp.MustCompile(`^[a-z][a-z0-9_]*$`)

// featureData fills the feature templates.
type featureData struct {
	Name     string // folder and package: api_keys
	Pkg      string
	Type     string // the model: ApiKey
	Plural   string // the Deps field: ApiKeys
	Words    string // in prose: api key
	Article  string // A or An, before Words
	Module   string
	DB       bool
	Problems bool
}

// AddFeature writes a feature with no routes yet: its spec.yml (with a
// component for its model), Operations and a test, models/<name>.go, and
// with the db part its repo, port and queries file; with problems too, its
// not-found error. It returns the files it wrote. Build wires the feature
// once it has a route (ts add route runs Wire).
func AddFeature(root, name string) ([]string, error) {
	if !featureName.MatchString(name) {
		return nil, fmt.Errorf("feature name %q: lowercase words joined by underscores, plural, like widgets or api_keys", name)
	}
	module, err := layout.Module(root)
	if err != nil {
		return nil, err
	}
	db, err := layout.HasDB(root)
	if err != nil {
		return nil, err
	}
	problems, err := layout.HasProblems(root)
	if err != nil {
		return nil, err
	}
	plural := pascal(strings.ReplaceAll(name, "_", "-"))
	single := strings.TrimSuffix(plural, "s")
	words := strings.ToLower(strings.TrimSuffix(strings.ReplaceAll(name, "_", " "), "s"))
	article := "A"
	if strings.ContainsAny(words[:1], "aeiou") {
		article = "An"
	}
	d := featureData{
		Name:     name,
		Pkg:      name,
		Type:     single,
		Plural:   plural,
		Words:    words,
		Article:  article,
		Module:   module,
		DB:       db,
		Problems: problems,
	}
	dir := filepath.Join(layout.FeaturesDir, name)
	files := map[string]string{
		filepath.Join(dir, layout.FeatureSpec):   "spec.yml.tmpl",
		filepath.Join(dir, "operations.go"):      "operations.go.tmpl",
		filepath.Join(dir, "operations_test.go"): "operations_test.go.tmpl",
		filepath.Join("models", name+".go"):      "models.go.tmpl",
	}
	if db {
		files[filepath.Join(dir, "repo.go")] = "repo.go.tmpl"
		files[filepath.Join("ports", name+".go")] = "ports.go.tmpl"
		files[filepath.Join(layout.QueriesDir, name+".sql")] = "queries.sql.tmpl"
	}
	for rel := range files {
		_, err := os.Stat(filepath.Join(root, rel))
		if err == nil {
			return nil, fmt.Errorf("%s already exists", rel)
		}
		if !errors.Is(err, os.ErrNotExist) {
			return nil, err
		}
	}
	var written []string
	for rel, tmpl := range files {
		src, err := render(tmpl, d)
		if err != nil {
			return nil, err
		}
		path := filepath.Join(root, rel)
		err = os.MkdirAll(filepath.Dir(path), 0o750)
		if err != nil {
			return nil, err
		}
		err = os.WriteFile(path, src, 0o644) //nolint:gosec // source, readable like the rest of the tree
		if err != nil {
			return nil, err
		}
		written = append(written, rel)
	}
	if db && problems {
		p, err := AddProblem(root, Problem{Slug: "not-found", Shared: true, Error: "Err" + single + "NotFound", Detail: d.Words + " not found"})
		switch {
		case errors.Is(err, ErrExists):
		case err != nil:
			return written, fmt.Errorf("the feature's not-found error: %w", err)
		default:
			rel, _ := filepath.Rel(root, p)
			written = append(written, rel)
		}
	}
	return written, nil
}

// render fills a feature template; Go comes out gofmt'd.
func render(name string, d featureData) ([]byte, error) {
	t, err := template.ParseFS(templates, "templates/feature/"+name)
	if err != nil {
		return nil, err
	}
	var b bytes.Buffer
	err = t.Execute(&b, d)
	if err != nil {
		return nil, fmt.Errorf("%s: %w", name, err)
	}
	if strings.HasSuffix(name, ".go.tmpl") {
		out, err := format.Source(b.Bytes())
		if err != nil {
			return nil, fmt.Errorf("%s: %w\n%s", name, err, b.String())
		}
		return out, nil
	}
	return b.Bytes(), nil
}
