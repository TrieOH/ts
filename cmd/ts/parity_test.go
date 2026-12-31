package main

import (
	"errors"
	"fmt"
	"maps"
	"os"
	"path/filepath"
	"reflect"
	"slices"
	"strings"
	"testing"

	"github.com/TrieOH/ts/internal/layout"
	"github.com/TrieOH/ts/internal/prompt"
	"github.com/TrieOH/ts/internal/scaffold"

	"go.yaml.in/yaml/v3"
)

// TestParity takes every operation out of a real repo's Backends and puts
// it back with the `ts add route … -y` command line that describes it, up
// to the spec (no stub, no gen). What comes back must match, except for
// what stays hand-written: the texts, the examples and x-problems. It
// works on a copy: THETREE=/path/to/thetree go test ./cmd/ts -run Parity
func TestParity(t *testing.T) {
	repo := os.Getenv("THETREE")
	if repo == "" {
		t.Skip("THETREE isn't set to a checkout of TheTree")
	}
	repo, err := filepath.Abs(repo)
	if err != nil {
		t.Fatal(err)
	}
	specs, err := filepath.Glob(filepath.Join(repo, "api", "*", layout.FeaturesDir, "*", layout.FeatureSpec))
	if err != nil || len(specs) == 0 {
		t.Fatalf("no feature specs in %s (%v)", repo, err)
	}
	tmp := t.TempDir()
	err = os.CopyFS(filepath.Join(tmp, "api"), os.DirFS(filepath.Join(repo, "api")))
	if err != nil {
		t.Fatal(err)
	}
	total, same := 0, 0
	for _, spec := range specs {
		rel, err := filepath.Rel(repo, spec)
		if err != nil {
			t.Fatal(err)
		}
		spec = filepath.Join(tmp, rel)
		feature := filepath.Base(filepath.Dir(spec))
		root := strings.TrimSuffix(filepath.Dir(spec), string(filepath.Separator)+filepath.Join(layout.FeaturesDir, feature))
		for _, o := range operations(t, spec) {
			total++
			if t.Run(filepath.Base(root)+"/"+o.id, func(t *testing.T) { readd(t, root, feature, spec, o) }) {
				same++
			}
		}
	}
	t.Logf("%d of %d operations come back the same", same, total)
}

// operation is one operation of a feature's spec.yml, and the lines it
// takes there.
type operation struct {
	path, method, id string
	from, to         int // 0-based, to excluded
	spec             map[string]any
}

func operations(t *testing.T, spec string) []operation {
	t.Helper()
	src, err := os.ReadFile(spec) //nolint:gosec // a copy of source
	if err != nil {
		t.Fatal(err)
	}
	var doc struct {
		Paths yaml.Node `yaml:"paths"`
	}
	err = yaml.Unmarshal(src, &doc)
	if err != nil {
		t.Fatal(err)
	}
	lines := strings.Split(string(src), "\n")
	var ops []operation
	for i := 0; i+1 < len(doc.Paths.Content); i += 2 {
		path, item := doc.Paths.Content[i], doc.Paths.Content[i+1]
		for j := 0; j+1 < len(item.Content); j += 2 {
			key := item.Content[j]
			o := operation{path: path.Value, method: key.Value, from: key.Line - 1}
			err = item.Content[j+1].Decode(&o.spec)
			if err != nil {
				t.Fatal(err)
			}
			o.id, _ = o.spec["operationId"].(string)
			for o.to = o.from + 1; o.to < len(lines); o.to++ {
				l := lines[o.to]
				if strings.TrimSpace(l) != "" && len(l)-len(strings.TrimLeft(l, " ")) < key.Column {
					break
				}
			}
			if len(item.Content) == 2 {
				o.from = path.Line - 1
			}
			ops = append(ops, o)
		}
	}
	return ops
}

// readd takes o out of the spec, puts it back as ts add route would, and
// compares the two. The spec ends as it was.
func readd(t *testing.T, root, feature, spec string, o operation) {
	t.Helper()
	original, err := os.ReadFile(spec) //nolint:gosec // a copy of source
	if err != nil {
		t.Fatal(err)
	}
	defer func() {
		err := os.WriteFile(spec, original, 0o644) //nolint:gosec // a copy of source
		if err != nil {
			t.Fatal(err)
		}
	}()
	lines := strings.Split(string(original), "\n")
	err = os.WriteFile(spec, []byte(strings.Join(slices.Delete(lines, o.from, o.to), "\n")), 0o644) //nolint:gosec // a copy of source
	if err != nil {
		t.Fatal(err)
	}

	args, err := commandLine(root, feature, o)
	if err != nil {
		t.Fatalf("no flags describe it: %v", err)
	}
	info, err := scaffold.Inspect(root)
	if err != nil {
		t.Fatal(err)
	}
	c, err := parse(args)
	if err != nil {
		t.Fatal(err)
	}
	flow, init, err := c.request()
	if err != nil {
		t.Fatal(err)
	}
	p := &place{cwd: root, root: root, infos: map[string]*scaffold.Info{root: info}}
	a := prompt.NewAnswers(init)
	err = prompt.Auto(func(a *prompt.Answers) []prompt.Step { return p.steps(flow, a) }, a)
	if err != nil {
		t.Fatalf("ts %s: %v", strings.Join(args, " "), err)
	}
	r, _ := route(a)
	_, err = scaffold.AddRoute(root, r)
	if err != nil {
		t.Fatalf("ts %s: %v", strings.Join(args, " "), err)
	}
	for _, got := range operations(t, spec) {
		if got.id != o.id {
			continue
		}
		want, back := withoutTexts(o.spec), withoutTexts(got.spec)
		if got.path != o.path || got.method != o.method || !reflect.DeepEqual(want, back) {
			w, _ := yaml.Marshal(want)
			g, _ := yaml.Marshal(back)
			t.Errorf("ts %s\nwrote %s %s\n%s\nwant %s %s\n%s", strings.Join(args, " "), got.method, got.path, g, o.method, o.path, w)
		}
		return
	}
	t.Errorf("ts %s: no %s in the spec", strings.Join(args, " "), o.id)
}

// withoutTexts is v without the texts, the examples and x-problems.
func withoutTexts(v any) any {
	switch v := v.(type) {
	case map[string]any:
		out := map[string]any{}
		for k, e := range v {
			if !slices.Contains([]string{"summary", "description", "example", "examples", "x-problems"}, k) {
				out[k] = withoutTexts(e)
			}
		}
		// ts writes the path parameters first; their order says nothing.
		if params, ok := out["parameters"].([]any); ok {
			slices.SortStableFunc(params, func(a, b any) int { return strings.Compare(fmt.Sprint(a), fmt.Sprint(b)) })
		}
		return out
	case []any:
		out := make([]any, len(v))
		for i, e := range v {
			out[i] = withoutTexts(e)
		}
		return out
	}
	return v
}

// commandLine is the ts command that describes o.
func commandLine(root, feature string, o operation) ([]string, error) {
	args := []string{"add", "route", feature, o.method, o.path, "-y", "--op", o.id}
	tags, _ := o.spec["tags"].([]any)
	if len(tags) != 1 {
		return nil, fmt.Errorf("%d tags", len(tags))
	}
	args = append(args, "--tag", fmt.Sprint(tags[0]))

	params, _ := o.spec["parameters"].([]any)
	for _, v := range params {
		param, _ := v.(map[string]any)
		name, in, typ, required, err := parameterFlag(root, feature, param)
		if err != nil {
			return nil, err
		}
		switch {
		case in == "path":
			args = append(args, "--param", name+"="+typ)
		case required:
			args = append(args, "--query", name+"="+typ+",required")
		default:
			args = append(args, "--query", name+"="+typ)
		}
	}

	security := "default"
	if v, ok := o.spec["security"].([]any); ok {
		names := []string{}
		for _, s := range v {
			for name := range s.(map[string]any) {
				names = append(names, name)
			}
		}
		security = strings.Join(names, ",")
		if security == "" {
			security = "public"
		}
	}
	args = append(args, "--security", security)
	if scope, ok := o.spec["x-scope"]; ok {
		args = append(args, "--scope", fmt.Sprint(scope))
	}
	if _, ok := o.spec["x-cache"]; ok {
		args = append(args, "--cache")
	}

	body := "none"
	if b, ok := o.spec["requestBody"].(map[string]any); ok {
		body = component(schemaOf(b))
		if body == "" {
			return nil, errors.New("the body's schema has no name")
		}
	}
	args = append(args, "--body", body)
	answers, err := responseFlags(o)
	return append(args, answers...), err
}

// responseFlags is the part of commandLine about what o answers.
func responseFlags(o operation) ([]string, error) {
	responses, _ := o.spec["responses"].(map[string]any)
	statuses := slices.Sorted(maps.Keys(responses))
	if len(statuses) == 0 {
		return nil, errors.New("no responses")
	}
	first, _ := responses[statuses[0]].(map[string]any)
	schema := schemaOf(first)
	response, shape := component(schema), "--one"
	if props, ok := schema["properties"].(map[string]any); ok && len(props) == 1 {
		items, _ := props["items"].(map[string]any)
		element, _ := items["items"].(map[string]any)
		response, shape = component(element), "--list"
	}
	switch {
	case schema == nil:
		response = "none"
	case response == "":
		return nil, errors.New("the response's schema has no name")
	}
	if len(statuses) == 2 && statuses[1] == "204" {
		shape = "--optional"
	}
	return []string{shape, "--response", response, "--status", statuses[0]}, nil
}

// parameterFlag is what --param or --query say for a parameter. A shared
// header parameter goes as a --query: only its reference is written.
func parameterFlag(root, feature string, param map[string]any) (name, in, typ string, required bool, err error) {
	if ref, ok := param["$ref"].(string); ok {
		file := filepath.Join(root, layout.SpecFile)
		if strings.HasPrefix(ref, "#") {
			file = filepath.Join(root, layout.FeaturesDir, feature, layout.FeatureSpec)
		}
		src, err := os.ReadFile(file) //nolint:gosec // a copy of source
		if err != nil {
			return "", "", "", false, err
		}
		var doc struct {
			Components struct {
				Parameters map[string]struct{ Name, In string }
			}
		}
		err = yaml.Unmarshal(src, &doc)
		if err != nil {
			return "", "", "", false, err
		}
		p := doc.Components.Parameters[component(param)]
		return strings.ToLower(strings.ReplaceAll(p.Name, "-", "_")), p.In, "param:" + component(param), false, nil
	}
	name, _ = param["name"].(string)
	in, _ = param["in"].(string)
	required, _ = param["required"].(bool)
	if in != "path" && in != "query" {
		return "", "", "", false, fmt.Errorf("%s is in: %s, and not a shared parameter", name, in)
	}
	schema, _ := param["schema"].(map[string]any)
	return name, in, goType(schema), required, nil
}

// goType is the parameter type (see scaffold.Param) that writes schema.
func goType(schema map[string]any) string {
	if name := component(schema); name != "" {
		return "schema:" + name
	}
	if items, ok := schema["items"].(map[string]any); ok {
		return "[]" + goType(items)
	}
	if t, ok := schema["x-go-type"].(string); ok {
		if imp, ok := schema["x-go-type-import"].(map[string]any); ok {
			t += "@" + fmt.Sprint(imp["path"])
		}
		return t
	}
	format, _ := schema["format"].(string)
	switch schema["type"] {
	case "integer":
		if format == "" {
			return "int"
		}
		return format
	case "number":
		return "float64"
	case "boolean":
		return "bool"
	}
	switch format {
	case "uuid":
		return "uuid.UUID"
	case "date-time":
		return "time.Time"
	}
	return "string"
}

// schemaOf is the JSON schema of a request body or a response.
func schemaOf(v map[string]any) map[string]any {
	content, _ := v["content"].(map[string]any)
	media, _ := content["application/json"].(map[string]any)
	schema, _ := media["schema"].(map[string]any)
	return schema
}

// component is the name a $ref points at, or "".
func component(v map[string]any) string {
	ref, _ := v["$ref"].(string)
	return ref[strings.LastIndex(ref, "/")+1:]
}
