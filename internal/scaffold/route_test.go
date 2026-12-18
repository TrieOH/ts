package scaffold

import (
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/TrieOH/ts/internal/layout"
	"github.com/TrieOH/ts/internal/problemgen"
)

func TestDefaultOp(t *testing.T) {
	for _, c := range []struct {
		method, path string
		singleItem   bool
		want         string
	}{
		{"get", "/widgets", false, "listWidgets"},
		{"get", "/widgets/{widget_id}", false, "getWidget"},
		{"get", "/widgets/{widget_id}/draft", false, "listDraft"},
		{"get", "/widgets/{widget_id}/draft", true, "getDraft"},
		{"get", "/widgets/{widget_id}/status", true, "getStatus"},
		{"get", "/people", false, "listPeople"},
		{"get", "/people/{person_id}", false, "getPerson"},
		{"get", "/people/{person_id}", true, "getPerson"},
		{"post", "/people", false, "createPerson"},
		{"get", "/categories/{category_id}", false, "getCategory"},
		{"post", "/widgets", false, "createWidget"},
		{"put", "/widgets/{widget_id}", false, "updateWidget"},
		{"patch", "/widgets/{widget_id}", false, "updateWidget"},
		{"delete", "/widgets/{widget_id}", false, "deleteWidget"},
		{"get", "/forms/{form_id}/api_keys", false, "listApiKeys"},
		{"post", "/forms/{form_id}/webhook-endpoints", false, "createWebhookEndpoint"},
		{"get", "/shops/{shop_slug}:by-slug/widgets/{code}:by_code", false, "getWidgetByCode"},
		{"get", "/shops/{shop_slug}:by-slug/widgets", false, "listWidgets"},
		{"post", "/widgets/{widget_id}:archive", false, "archiveWidget"},
		{"post", "/projects/{project_id}/domain:verify", false, "verifyDomain"},
	} {
		if got := defaultOp(c.method, c.path, c.singleItem); got != c.want {
			t.Errorf("%s %s (single=%v): got %s, want %s", c.method, c.path, c.singleItem, got, c.want)
		}
	}
}

const featureSpec = `# The widgets feature.
paths:
  /widgets:
    get:
      tags: [widgets]
      operationId: listWidgets
      responses:
        '200':
          description: Widgets

components:
  schemas:
    Widget:
      type: object
`

func TestAddRouteToAnExistingPath(t *testing.T) {
	got := edit(t, featureSpec, func(f *yamlFile) error {
		return f.addRoute(Route{Feature: "widgets", Path: "/widgets", Body: "Widget", Response: "Widget"}, "post", "createWidget", true, nil)
	})
	want := strings.Replace(featureSpec, "          description: Widgets\n", `          description: Widgets
    post:
      tags: [widgets]
      operationId: createWidget
      summary: Create widget
      description: Create widget.
      requestBody:
        required: true
        content:
          application/json:
            schema:
              $ref: '#/components/schemas/Widget'
      x-problems: [not-implemented]
      responses:
        '201':
          description: Create widget
          content:
            application/json:
              schema:
                $ref: '#/components/schemas/Widget'
`, 1)
	if got != want {
		t.Errorf("got:\n%s\nwant:\n%s", got, want)
	}
}

func TestAddRouteWithANewPath(t *testing.T) {
	got := edit(t, featureSpec, func(f *yamlFile) error {
		return f.addRoute(Route{Feature: "widgets", Path: "/shops/{shop_id}/widgets/{widget_id}"}, "delete", "deleteWidget", false, map[string]string{"shop_id": "ShopID"})
	})
	want := strings.Replace(featureSpec, "          description: Widgets\n", `          description: Widgets

  /shops/{shop_id}/widgets/{widget_id}:
    delete:
      tags: [widgets]
      operationId: deleteWidget
      summary: Delete widget
      description: Delete widget.
      parameters:
        - $ref: '../../../api-spec.yml#/components/parameters/ShopID'
        - name: widget_id
          in: path
          required: true
          description: Widget id.
          schema:
            type: string
      responses:
        '204':
          description: Done
`, 1)
	if got != want {
		t.Errorf("got:\n%s\nwant:\n%s", got, want)
	}
}

func TestAddRouteRefusesTakenNames(t *testing.T) {
	for name, do := range map[string]func(*yamlFile) error{
		"method": func(f *yamlFile) error {
			return f.addRoute(Route{Feature: "widgets", Path: "/widgets"}, "get", "listAll", false, nil)
		},
		"operationId": func(f *yamlFile) error {
			return f.addRoute(Route{Feature: "widgets", Path: "/other"}, "get", "listWidgets", false, nil)
		},
	} {
		f, err := parseYAML("spec.yml", []byte(featureSpec))
		if err != nil {
			t.Fatal(err)
		}
		if do(f) == nil {
			t.Errorf("a taken %s was accepted", name)
		}
	}
}

func TestAddRouteMakesPaths(t *testing.T) {
	got := edit(t, "# only components\ncomponents: {}\n", func(f *yamlFile) error {
		return f.addRoute(Route{Feature: "widgets", Path: "/widgets"}, "get", "listWidgets", false, nil)
	})
	if !strings.HasPrefix(got, "# only components\npaths:\n  /widgets:\n    get:\n") {
		t.Errorf("got:\n%s", got)
	}
}

func TestAddRouteWithParamsSecurityAndAList(t *testing.T) {
	got := edit(t, featureSpec, func(f *yamlFile) error {
		return f.addRoute(Route{
			Feature:  "widgets",
			Path:     "/shops/{shop_id}/widgets/{widget_id}/parts",
			Response: "Widget",
			List:     true,
			Params: []Param{
				{Name: "widget_id", In: "path", Type: "int64"},
				{Name: "page", In: "query", Type: "int"},
				{Name: "ids", In: "query", Type: "[]schema:UUID", Required: true},
				{Name: "project_id", In: "query"},
				{Name: "slug", In: "query", Type: "slug.Slug", Import: "example.com/slug"},
			},
			Description: "Lists a widget's parts: all of them.",
			Security:    []string{"bearerAuth", "apiKeyAuth"},
			Scope:       "platform-only",
		}, "get", "listParts", true, map[string]string{"shop_id": "ShopID", "?project_id": "ProjectIDQuery"})
	})
	want := `    get:
      tags: [widgets]
      operationId: listParts
      summary: List parts
      description: "Lists a widget's parts: all of them."
      security:
        - bearerAuth: []
        - apiKeyAuth: []
      x-scope: platform-only
      parameters:
        - $ref: '../../../api-spec.yml#/components/parameters/ShopID'
        - name: widget_id
          in: path
          required: true
          description: Widget id.
          schema:
            type: integer
            format: int64
        - name: page
          in: query
          required: false
          description: Page.
          schema:
            type: integer
            x-go-type: int
        - name: ids
          in: query
          required: true
          description: Ids.
          schema:
            type: array
            items:
              $ref: '../../../api-spec.yml#/components/schemas/UUID'
        - $ref: '../../../api-spec.yml#/components/parameters/ProjectIDQuery'
        - name: slug
          in: query
          required: false
          description: Slug.
          schema:
            type: string
            x-go-type: slug.Slug
            x-go-type-import:
              path: example.com/slug
      x-problems: [not-implemented]
      responses:
        '200':
          description: List parts
          content:
            application/json:
              schema:
                type: object
                required: [items]
                properties:
                  items:
                    type: array
                    items:
                      $ref: '#/components/schemas/Widget'
`
	if !strings.Contains(got, want) {
		t.Errorf("got:\n%s\nwant it to contain:\n%s", got, want)
	}
}

func TestAddRoutePublic(t *testing.T) {
	got := edit(t, featureSpec, func(f *yamlFile) error {
		return f.addRoute(Route{Feature: "widgets", Path: "/widgets/{widget_id}", Public: true, Cache: true}, "get", "getWidget", false, nil)
	})
	if !strings.Contains(got, "      security: []\n      x-cache: shared\n") {
		t.Errorf("got:\n%s", got)
	}
}

func TestCheckType(t *testing.T) {
	for typ, ok := range map[string]bool{
		"": true, "int": true, "[]string": true, "[][]int64": true, "schema:UUID": true, "[]schema:UUID": true,
		"param:ProjectID": true, "slug.Slug": true, "*time.Time": true,
		"[]": false, "schema:": false, "param:": false, "not a type": false, "a.b.c": false,
	} {
		err := CheckType(typ)
		if (err == nil) != ok {
			t.Errorf("CheckType(%q) = %v", typ, err)
		}
	}
}

func TestAddSchema(t *testing.T) {
	got := edit(t, "paths: {}\n", func(f *yamlFile) error { return f.addSchema("NewWidget", "A widget to make.", "shop/models") })
	want := "paths: {}\n\ncomponents:\n  schemas:\n    NewWidget:\n      x-go-type: models.NewWidget\n      x-go-type-import:\n        path: shop/models\n      type: object\n      description: A widget to make.\n      properties: {}\n"
	if got != want {
		t.Errorf("got:\n%q\nwant:\n%q", got, want)
	}
	got = edit(t, featureSpec, func(f *yamlFile) error { return f.addSchema("WidgetPatch", "x", "shop/models") })
	if !strings.HasSuffix(got, "    Widget:\n      type: object\n    WidgetPatch:\n      x-go-type: models.WidgetPatch\n      x-go-type-import:\n        path: shop/models\n      type: object\n      description: x\n      properties: {}\n") {
		t.Errorf("got:\n%s", got)
	}
}

func TestAddRouteScopeChecksAndInspect(t *testing.T) {
	root := t.TempDir()
	spec := `openapi: 3.1.0
x-before-handler:
  schemes:
    bearerAuth: [unauthenticated]
  scopes:
    platform-only: [forbidden]
paths: {}
components:
  schemas: {}
  securitySchemes:
    bearerAuth:
      type: http
      scheme: bearer
`
	err := os.WriteFile(filepath.Join(root, layout.SpecFile), []byte(spec), 0o600)
	if err != nil {
		t.Fatal(err)
	}
	err = os.WriteFile(filepath.Join(root, layout.ProblemsFile), []byte("components:\n  schemas: {}\n"), 0o600)
	if err != nil {
		t.Fatal(err)
	}
	cmdDir := filepath.Join(root, "cmd", "shopd")
	err = os.MkdirAll(cmdDir, 0o750)
	if err != nil {
		t.Fatal(err)
	}
	err = os.WriteFile(filepath.Join(cmdDir, "main.go"), []byte("package main\nfunc main() {}\n"), 0o600)
	if err != nil {
		t.Fatal(err)
	}
	featDir := filepath.Join(root, layout.FeaturesDir, "widgets")
	err = os.MkdirAll(featDir, 0o750)
	if err != nil {
		t.Fatal(err)
	}
	err = os.WriteFile(filepath.Join(featDir, layout.FeatureSpec), []byte("paths: {}\n"), 0o600)
	if err != nil {
		t.Fatal(err)
	}

	// Inspect reads x-before-handler.scopes even when no route uses them yet.
	info, err := Inspect(root)
	if err != nil {
		t.Fatal(err)
	}
	if !slices.Contains(info.Scopes, "platform-only") {
		t.Errorf("Inspect scopes = %v, want platform-only", info.Scopes)
	}

	// Undeclared scope fails upfront before touching feature spec.
	_, err = AddRoute(root, Route{Feature: "widgets", Method: "GET", Path: "/widgets", Scope: "widgets:write"})
	if err == nil || !strings.Contains(err.Error(), "x-before-handler.scopes") || !strings.Contains(err.Error(), "platform-only") {
		t.Errorf("undeclared scope: got %v", err)
	}

	// Public route with scope fails upfront.
	_, err = AddRoute(root, Route{Feature: "widgets", Method: "GET", Path: "/widgets", Public: true, Scope: "platform-only"})
	if err == nil || !strings.Contains(err.Error(), "public route") {
		t.Errorf("public route with scope: got %v", err)
	}
}

func TestUndeclaredScopeSuggestionPassesProblemgen(t *testing.T) {
	w := testApp(t)
	root := filepath.Join(w.Root, "api", "shopd")
	_, err := NewBackend(w, root, BackendOptions{
		Name:  "shopd",
		Parts: Parts{Problems: true, Auth: true},
	})
	if err != nil {
		t.Fatal(err)
	}
	_, err = AddFeature(root, "widgets")
	if err != nil {
		t.Fatal(err)
	}

	// Undeclared scope suggests insufficient-role (not forbidden).
	_, err = AddRoute(root, Route{
		Feature: "widgets",
		Method:  "DELETE",
		Path:    "/widgets/{widget_id}",
		Scope:   "widgets:write",
	})
	if err == nil || !strings.Contains(err.Error(), "widgets:write: [insufficient-role]") {
		t.Fatalf("undeclared scope: got %v, want suggestion with insufficient-role", err)
	}

	// Following the suggestion makes AddRoute and problemgen.Run succeed cleanly.
	specPath := filepath.Join(root, layout.SpecFile)
	raw, err := os.ReadFile(specPath) //nolint:gosec // test temp dir
	if err != nil {
		t.Fatal(err)
	}
	updated := strings.Replace(string(raw), "x-before-handler:\n", "x-before-handler:\n  scopes:\n    widgets:write: [insufficient-role]\n", 1)
	if updated == string(raw) {
		t.Fatalf("expected x-before-handler in %s", specPath)
	}
	err = os.WriteFile(specPath, []byte(updated), 0o600) //nolint:gosec // test temp dir
	if err != nil {
		t.Fatal(err)
	}
	_, err = AddRoute(root, Route{
		Feature: "widgets",
		Method:  "DELETE",
		Path:    "/widgets/{widget_id}",
		Scope:   "widgets:write",
	})
	if err != nil {
		t.Fatalf("AddRoute after declaring suggested scope: %v", err)
	}
	err = problemgen.Run(specPath, filepath.Join(root, layout.BundleFile), filepath.Join(root, layout.ProblemsGoFile))
	if err != nil {
		t.Fatalf("problemgen.Run after declaring suggested scope: %v", err)
	}
}

func TestUUIDBindsTheStandardLibrary(t *testing.T) {
	at := func(d int, s string) string { return strings.Repeat("  ", d) + s }
	got := strings.Join(typeSchema(at, nil, "uuid.UUID", ""), "\n")
	want := "type: string\nformat: uuid\nx-go-type: uuid.UUID\nx-go-type-import:\n  path: uuid"
	if got != want {
		t.Errorf("uuid.UUID schema:\n%s\nwant:\n%s", got, want)
	}
}
