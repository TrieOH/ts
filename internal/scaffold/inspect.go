package scaffold

import (
	"errors"
	"maps"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strconv"
	"strings"

	"github.com/TrieOH/ts/internal/layout"
	"github.com/TrieOH/ts/internal/problemgen"

	"go.yaml.in/yaml/v3"
)

// Info is what the questions of ts add need to know about a Backend: what
// it has already, to suggest from and to check against.
type Info struct {
	Parts         Parts
	Features      []string
	Routes        []RouteInfo
	Schemas       []string          // api-spec.yml's component schemas, no problems
	Params        map[string]string // shared parameters: path name, or ?query name → component
	Schemes       []string          // security schemes
	Default       []string          // the spec's default security schemes
	Scopes        []string          // x-scope values the operations use
	Problems      map[string]int    // problem slug → status, the Backend's own
	Shared        []string          // the shared problems' slugs (../problems.yml)
	Migrations    int
	Tags          map[string][]string          // feature → the tags its operations use, the most used first
	FeatureParams map[string]map[string]string // feature → its own parameters, like Params
}

// RouteInfo is one operation the Backend declares.
type RouteInfo struct {
	Feature, Method, Path, Op string
}

// Inspect reads the Backend at root.
func Inspect(root string) (*Info, error) {
	info := &Info{Params: map[string]string{}, Problems: map[string]int{}, Tags: map[string][]string{}, FeatureParams: map[string]map[string]string{}}
	var err error
	info.Parts, err = DetectParts(root)
	if err != nil {
		return nil, err
	}
	spec, err := readYAML(filepath.Join(root, layout.SpecFile))
	if err != nil {
		return nil, err
	}
	info.Schemas, err = schemaKeys(spec.path)
	if err != nil {
		return nil, err
	}
	info.Params, err = sharedParameters(spec.path)
	if err != nil {
		return nil, err
	}
	info.readRootSecurity(spec.root)

	entries, err := os.ReadDir(filepath.Join(root, layout.FeaturesDir))
	if err != nil && !errors.Is(err, os.ErrNotExist) {
		return nil, err
	}
	for _, e := range entries {
		f, err := readYAML(filepath.Join(root, layout.FeaturesDir, e.Name(), layout.FeatureSpec))
		if errors.Is(err, os.ErrNotExist) {
			continue
		}
		if err != nil {
			return nil, err
		}
		info.Features = append(info.Features, e.Name())
		info.readFeature(e.Name(), f)
	}
	pf, err := readYAML(filepath.Join(root, layout.ProblemsFile))
	if err == nil {
		maps.Copy(info.Problems, problems(pf.root))
	} else if !errors.Is(err, os.ErrNotExist) {
		return nil, err
	}
	sharedPath, ok, err := layout.FindSharedProblems(root)
	if err != nil {
		return nil, err
	}
	if ok {
		f, err := readYAML(sharedPath)
		if err != nil {
			return nil, err
		}
		for slug := range problems(f.root) {
			info.Shared = append(info.Shared, slug)
		}
	}
	slices.Sort(info.Shared)
	migrations, _ := filepath.Glob(filepath.Join(root, layout.MigrationsDir, "*.sql"))
	for _, m := range migrations {
		if sub := migrationFile.FindStringSubmatch(filepath.Base(m)); sub != nil {
			n, _ := strconv.Atoi(sub[1])
			info.Migrations = max(info.Migrations, n)
		}
	}
	return info, nil
}

func (info *Info) readRootSecurity(root *yaml.Node) {
	components, _ := child(root, "components")
	info.Schemes = keys(mustChild(components, "securitySchemes"))
	if sec, _ := child(root, "security"); sec != nil {
		for _, block := range sec.Content {
			info.Default = append(info.Default, keys(block)...)
		}
	}
	if bh, _ := child(root, "x-before-handler"); bh != nil {
		for _, sc := range keys(mustChild(bh, "scopes")) {
			if !slices.Contains(info.Scopes, sc) {
				info.Scopes = append(info.Scopes, sc)
			}
		}
	}
}

func (info *Info) readFeature(name string, f *yamlFile) {
	info.Tags[name] = f.tags()
	info.FeatureParams[name] = paramComponents(f.root)
	paths, _ := child(f.root, "paths")
	if paths != nil && paths.Kind == yaml.MappingNode {
		for i := 0; i+1 < len(paths.Content); i += 2 {
			item := paths.Content[i+1]
			if item.Kind != yaml.MappingNode {
				continue
			}
			for j := 0; j+1 < len(item.Content); j += 2 {
				op := item.Content[j+1]
				id, _ := child(op, "operationId")
				if id == nil {
					continue
				}
				info.Routes = append(info.Routes, RouteInfo{Feature: name, Method: strings.ToUpper(item.Content[j].Value), Path: paths.Content[i].Value, Op: id.Value})
				if s, _ := child(op, "x-scope"); s != nil && !slices.Contains(info.Scopes, s.Value) {
					info.Scopes = append(info.Scopes, s.Value)
				}
			}
		}
	}
	maps.Copy(info.Problems, problems(f.root))
}

// readProblems maps the slugs of the problems in a file to their statuses.
func readProblems(path string) (map[string]int, error) {
	f, err := readYAML(path)
	if err != nil {
		return nil, err
	}
	return problems(f.root), nil
}

// problems maps the slugs of a file's x-problem schemas to their statuses.
func problems(root *yaml.Node) map[string]int {
	out := map[string]int{}
	components, _ := child(root, "components")
	schemas := mustChild(components, "schemas")
	if schemas == nil {
		return out
	}
	for i := 1; i < len(schemas.Content); i += 2 {
		p, _ := child(schemas.Content[i], "x-problem")
		if p == nil {
			continue
		}
		slug, _, _ := problemgen.Names(schemas.Content[i-1].Value, false)
		if own, _ := child(p, "slug"); own != nil {
			slug = own.Value
		}
		n := 0
		if status, _ := child(p, "status"); status != nil {
			n, _ = strconv.Atoi(status.Value)
		}
		out[slug] = n
	}
	return out
}

func mustChild(m *yaml.Node, key string) *yaml.Node {
	v, _ := child(m, key)
	if v == nil || v.Kind != yaml.MappingNode {
		return nil
	}
	return v
}

func keys(m *yaml.Node) []string {
	if m == nil || m.Kind != yaml.MappingNode {
		return nil
	}
	out := make([]string, 0, len(m.Content)/2)
	for i := 0; i < len(m.Content); i += 2 {
		out = append(out, m.Content[i].Value)
	}
	return out
}

// Exported checks, for the questions to validate answers as they're typed.
var (
	FeatureNamePattern = featureName
	BackendNamePattern = backendName
	PathPattern        = pathPattern
	OpPattern          = opPattern
	SlugPattern        = slugPattern
	MigrationPattern   = migrationName
	SchemaNamePattern  = schemaName
	ParamNamePattern   = queryPattern
	ErrorNamePattern   = regexp.MustCompile(`^Err[A-Z][A-Za-z0-9]*$`)
)

// DefaultOp is the operationId ts add route suggests for a method and path.
// When singleItem is true (e.g. --one or --optional), GET without a trailing
// path parameter suggests get<Single> instead of list<Plural>.
func DefaultOp(method, path string, singleItem bool) string {
	return defaultOp(strings.ToLower(method), path, singleItem)
}

// ModelType is the feature's model type: widgets → Widget, api_keys →
// ApiKey, people → Person, auth → Auth.
func ModelType(feature string) string {
	return pascal(strings.ReplaceAll(Singular(feature), "_", "-"))
}

// TitleCase is a problem's default title.
func TitleCase(slug string) string { return titleCase(slug) }

// Summary is an operationId as a sentence, the route's default summary.
func Summary(op string) string { return summary(op) }

// On reports whether the named part is on.
func (p Parts) On(name string) bool {
	switch name {
	case "problems":
		return p.Problems
	case "db":
		return p.DB
	case "auth":
		return p.Auth
	case "jobs":
		return p.Jobs
	case "email":
		return p.Email
	case "cloudflare":
		return p.Cloudflare
	}
	return false
}

// Planned is the Info of a Backend not made yet, with the parts named.
func Planned(names []string) *Info {
	info := &Info{Params: map[string]string{}, Problems: map[string]int{}, Tags: map[string][]string{}, FeatureParams: map[string]map[string]string{}}
	for _, n := range names {
		_ = info.Parts.Set(n)
	}
	if info.Parts.Auth {
		info.Schemes = []string{"bearerAuth", "apiKeyAuth"}
		info.Default = []string{"bearerAuth"}
	}
	return info
}

// Pascal turns a slug into an exported Go name: widget-sold-out →
// WidgetSoldOut.
func Pascal(slug string) string { return pascal(slug) }
