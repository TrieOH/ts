package scaffold

import (
	"strings"
	"testing"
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
