package scaffold

import (
	"embed"
	"errors"
	"fmt"
	"go/token"
	"os"
	"path/filepath"
	"regexp"
	"strings"

	"github.com/TrieOH/ts/internal/layout"
)

//go:embed templates
var templates embed.FS

var featureName = regexp.MustCompile(`^[a-z][a-z0-9_]*$`)

var irregularSingular = map[string]string{
	"people":   "person",
	"children": "child",
	"men":      "man",
	"women":    "woman",
}

// CheckFeatureName says what's wrong with a feature name, or nil.
func CheckFeatureName(name string) error {
	if !featureName.MatchString(name) {
		return fmt.Errorf("feature name %q: lowercase words joined by _, like widgets, auth or api_keys", name)
	}
	if token.IsKeyword(name) {
		return fmt.Errorf("feature name %q: Go keyword; pick another package name", name)
	}
	return nil
}

// Singular turns a snake_case feature name into its singular snake_case form:
// widgets → widget, api_keys → api_key, people → person, auth → auth,
// status → status, categories → category.
func Singular(name string) string {
	parts := strings.Split(name, "_")
	last := parts[len(parts)-1]
	switch {
	case irregularSingular[last] != "":
		parts[len(parts)-1] = irregularSingular[last]
	case len(last) > 3 && strings.HasSuffix(last, "ies"):
		parts[len(parts)-1] = strings.TrimSuffix(last, "ies") + "y"
	case len(last) > 1 && strings.HasSuffix(last, "s") &&
		!strings.HasSuffix(last, "ss") &&
		!strings.HasSuffix(last, "us") &&
		!strings.HasSuffix(last, "is"):
		parts[len(parts)-1] = strings.TrimSuffix(last, "s")
	}
	return strings.Join(parts, "_")
}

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
// with the db part its migration skeleton, empty repo, port and queries
// file; with problems too, its not-found error. It returns the files it
// wrote. Build wires the feature once it has a route (ts add route runs
// Wire).
func buildFeatureData(name, module string, db, problems bool) featureData {
	plural := pascal(strings.ReplaceAll(name, "_", "-"))
	singular := Singular(name)
	single := pascal(strings.ReplaceAll(singular, "_", "-"))
	words := strings.ToLower(strings.ReplaceAll(singular, "_", " "))
	article := "A"
	if words != "" && strings.ContainsAny(words[:1], "aeiou") {
		article = "An"
	}
	return featureData{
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
}

func AddFeature(root, name string) ([]string, error) {
	err := CheckFeatureName(name)
	if err != nil {
		return nil, err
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
	d := buildFeatureData(name, module, db, problems)
	single := d.Type
	dir := filepath.Join(layout.FeaturesDir, name)
	files := map[string]string{
		filepath.Join(dir, layout.FeatureSpec): "spec.yml.tmpl",
		filepath.Join(dir, "operations.go"):    "operations.go.tmpl",
		filepath.Join("models", name+".go"):    "models.go.tmpl",
	}
	if db {
		// An example of testing operations against a fake port, no Postgres.
		files[filepath.Join(dir, "operations_test.go")] = "operations_test.go.tmpl"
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
	if db {
		rel, err := tableMigration(root, d)
		if err != nil {
			return nil, err
		}
		written = append(written, rel)
	}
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

// tableMigration writes an empty migration skeleton for the feature's table
// and returns the migration's path.
func tableMigration(root string, d featureData) (string, error) {
	path, err := Migration(root, "create_"+d.Name)
	if err != nil {
		return "", err
	}
	src, err := render("migration.sql.tmpl", d)
	if err != nil {
		return "", err
	}
	err = os.WriteFile(path, src, 0o644) //nolint:gosec // source, readable like the rest of the tree
	if err != nil {
		return "", err
	}
	return filepath.Rel(root, path)
}

// render fills a feature template.
func render(name string, d featureData) ([]byte, error) {
	return renderFile("templates/feature/"+name, d)
}
