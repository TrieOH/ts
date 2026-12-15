package scaffold

import (
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/TrieOH/ts/internal/layout"
)

func TestDefaultOp(t *testing.T) {
	for _, c := range []struct{ method, path, want string }{
		{"get", "/widgets", "listWidgets"},
		{"get", "/widgets/{widget_id}", "getWidget"},
		{"post", "/widgets", "createWidget"},
		{"put", "/widgets/{widget_id}", "updateWidget"},
		{"patch", "/widgets/{widget_id}", "updateWidget"},
		{"delete", "/widgets/{widget_id}", "deleteWidget"},
		{"get", "/forms/{form_id}/api_keys", "listApiKeys"},
		{"post", "/forms/{form_id}/webhook-endpoints", "createWebhookEndpoint"},
		{"get", "/shops/{shop_slug}:by-slug/widgets/{code}:by_code", "getWidgetByCode"},
		{"get", "/shops/{shop_slug}:by-slug/widgets", "listWidgets"},
		{"post", "/widgets/{widget_id}:archive", "archiveWidget"},
		{"post", "/projects/{project_id}/domain:verify", "verifyDomain"},
	} {
		if got := defaultOp(c.method, c.path); got != c.want {
			t.Errorf("%s %s: got %s, want %s", c.method, c.path, got, c.want)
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
