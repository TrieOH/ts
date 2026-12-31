package gomodel

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	"go.yaml.in/yaml/v3"
)

// fill writes models as the package's one file, and returns the spec's
// schemas once filled.
func fill(t *testing.T, models, schemas string, requests ...string) (string, error) {
	t.Helper()
	return fillPatch(t, models, schemas, requests, nil)
}

func fillPatch(t *testing.T, models, schemas string, requests, patches []string) (string, error) {
	t.Helper()
	dir := t.TempDir()
	err := os.WriteFile(filepath.Join(dir, "models.go"), []byte("package models\n\n"+models), 0o600)
	if err != nil {
		t.Fatal(err)
	}
	m, err := Read(dir)
	if err != nil {
		t.Fatal(err)
	}
	var doc yaml.Node
	err = yaml.Unmarshal([]byte(schemas), &doc)
	if err != nil {
		t.Fatal(err)
	}
	err = Fill(m, doc.Content[0], "shop", requests, patches)
	if err != nil {
		return "", err
	}
	var out strings.Builder
	enc := yaml.NewEncoder(&out)
	enc.SetIndent(2)
	err = enc.Encode(doc.Content[0])
	if err != nil {
		t.Fatal(err)
	}
	return strings.ReplaceAll(out.String(), "  x-go-type-import:\n    path: shop/models\n", ""), nil
}

type fillCase struct {
	models, schemas string
	requests        []string
	patches         []string
	want            string
}

var fillCases = map[string]fillCase{
	"a response": {
		models: `
// Widget is private.
// @ A thing we sell.
// @
// @ Never deleted.
type Widget struct {
	ID uuid.UUID ` + "`json:\"id\"`" + `
	// private
	// @ What it's called.
	Name    string     ` + "`json:\"name\" example:\"lamp\"`" + `
	SoldAt  *time.Time ` + "`json:\"sold_at\"`" + `
	Note    *string    ` + "`json:\"note,omitempty\"`" + `
	Cents   int64      ` + "`json:\"cents\"`" + `
	Secret  string     ` + "`json:\"-\"`" + `
	private string
}`,
		schemas: "Widget: { x-go-type: models.Widget }",
		want: `Widget:
  type: object
  properties:
    id:
      type: string
      format: uuid
    name:
      type: string
      description: What it's called.
      example: lamp
    sold_at:
      type:
        - string
        - "null"
      format: date-time
    note:
      type: string
    cents:
      type: integer
      format: int64
  required:
    - id
    - name
    - sold_at
    - cents
  description: |-
    A thing we sell.

    Never deleted.
  x-go-type: models.Widget
`,
	},
	"a request: its rules, and what it must have": {
		models: `
type CreateInput struct {
	WidgetID uuid.UUID           ` + "`json:\"-\"`" + `
	Name     string              ` + "`json:\"name\" validate:\"required,max=20\"`" + `
	Cents    int                 ` + "`json:\"cents\" validate:\"gt=0,lte=100\"`" + `
	Email    string              ` + "`json:\"email,omitempty\" validate:\"omitempty,email\"`" + `
	Owner    *uuid.UUID          ` + "`json:\"owner\" validate:\"required\"`" + `
	Password string              ` + "`json:\"password\" validate:\"required,passwd,min=8,max=72\"`" + `
	Tags     []string            ` + "`json:\"tags,omitempty\" validate:\"max=3,dive,max=10\"`" + `
	About    patch.Field[string] ` + "`json:\"about\"`" + `
	IP       string              ` + "`json:\"ip\" validate:\"omitempty,ip\"`" + `
}`,
		schemas:  "NewWidget: { x-go-type: models.CreateInput }",
		requests: []string{"NewWidget"},
		want: `NewWidget:
  type: object
  properties:
    name:
      type: string
      maxLength: 20
      minLength: 1
    cents:
      type: integer
      minimum: 1
      maximum: 100
    email:
      type: string
      format: email
    owner:
      type: string
      format: uuid
    password:
      type: string
      format: password
      minLength: 8
      maxLength: 72
    tags:
      type: array
      items:
        type: string
        maxLength: 10
      maxItems: 3
    about:
      type:
        - string
        - "null"
    ip:
      type: string
  required:
    - name
    - cents
    - owner
    - password
  x-go-type: models.CreateInput
`,
	},
	"a PATCH: only a patch.Field takes null": {
		models: `
type Inner struct {
	Note *string ` + "`json:\"note\"`" + `
}

type PatchInput struct {
	Name  *string             ` + "`json:\"name\" validate:\"omitempty,min=1\"`" + `
	About patch.Field[string] ` + "`json:\"about\"`" + `
	Extra Inner               ` + "`json:\"extra\"`" + `
}`,
		schemas:  "PatchWidget: { x-go-type: models.PatchInput }",
		requests: []string{"PatchWidget"},
		patches:  []string{"PatchWidget"},
		want: `PatchWidget:
  type: object
  properties:
    name:
      type: string
      minLength: 1
    about:
      type:
        - string
        - "null"
    extra:
      type: object
      properties:
        note:
          type:
            - string
            - "null"
  required:
    - extra
  x-go-type: models.PatchInput
`,
	},
	"enums: a schema of its own, inline, and fewer values": {
		models: `
// @ How it goes.
type Status string

const (
	Open   Status = "open"
	Closed Status = "closed"
)

type Kind string

const KindBig Kind = "big"

type Widget struct {
	Now    Status  ` + "`json:\"now\"`" + `
	Was    *Status ` + "`json:\"was\"`" + `
	All    Status  ` + "`json:\"all\" validate:\"oneof=closed open\"`" + `
	Next   Status  ` + "`json:\"next\" validate:\"oneof=closed\"`" + `
	Size   Kind    ` + "`json:\"size\"`" + `
}`,
		schemas: "Status: { x-go-type: models.Status }\nWidget: { x-go-type: models.Widget }",
		want: `Status:
  type: string
  enum:
    - open
    - closed
  description: How it goes.
  x-go-type: models.Status
Widget:
  type: object
  properties:
    now:
      $ref: '#/components/schemas/Status'
    was:
      oneOf:
        - $ref: '#/components/schemas/Status'
        - type: "null"
    all:
      $ref: '#/components/schemas/Status'
    next:
      type: string
      enum:
        - closed
      description: How it goes.
    size:
      type: string
      enum:
        - big
  required:
    - now
    - was
    - all
    - next
    - size
  x-go-type: models.Widget
`,
	},
	"embedded and generic types, JSON and @type": {
		models: `
type Base struct {
	ID int ` + "`json:\"id\"`" + `
}

type Page[T any] struct {
	Items []T ` + "`json:\"items\"`" + `
}

type WidgetPage = Page[Widget]

// Release is written 1.2.
// @type string
type Release struct{ Major, Minor int }

type Widget struct {
	Base

	Version Release           ` + "`json:\"version\"`" + `
	Data    json.RawMessage   ` + "`json:\"data\"`" + `
	// @type []string
	URLs    json.RawMessage   ` + "`json:\"urls\"`" + `
	Labels  map[string]string ` + "`json:\"labels\"`" + `
}`,
		schemas: "Widget: { x-go-type: models.Widget }\nWidgetPage: { x-go-type: models.WidgetPage }",
		want: `Widget:
  type: object
  properties:
    id:
      type: integer
    version:
      type: string
    data:
      type: object
      additionalProperties: true
    urls:
      type: array
      items:
        type: string
    labels:
      type: object
      additionalProperties:
        type: string
  required:
    - id
    - version
    - data
    - urls
    - labels
  x-go-type: models.Widget
WidgetPage:
  type: object
  properties:
    items:
      type: array
      items:
        $ref: '#/components/schemas/Widget'
  required:
    - items
  x-go-type: models.WidgetPage
`,
	},
	"a schema that says more stays as written": {
		models:  "type Widget struct{}",
		schemas: "Widget:\n  x-go-type: models.Widget\n  type: string\nID:\n  x-go-type: uuid.UUID\n",
		want:    "Widget:\n  x-go-type: models.Widget\n  type: string\nID:\n  x-go-type: uuid.UUID\n",
	},
}

func TestFill(t *testing.T) {
	for name, c := range fillCases {
		t.Run(name, func(t *testing.T) {
			got, err := fillPatch(t, c.models, c.schemas, c.requests, c.patches)
			if err != nil {
				t.Fatal(err)
			}
			if got != c.want {
				t.Errorf("got:\n%s\nwant:\n%s", got, c.want)
			}
		})
	}
}

// A type that a request holds follows the request: what the request may leave
// out isn't required, though a response always has it.
func TestFillFollowsRequestsIntoTheirTypes(t *testing.T) {
	models := `
type Order struct {
	Items []Item ` + "`json:\"items\"`" + `
}

type Item struct {
	Label *string ` + "`json:\"label\"`" + `
}`
	schemas := "Order: { x-go-type: models.Order }\nItem: { x-go-type: models.Item }"
	required := "  required:\n    - label\n"
	response, err := fill(t, models, schemas)
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(response, required) {
		t.Errorf("a response's label is always there:\n%s", response)
	}
	request, err := fill(t, models, schemas, "Order")
	if err != nil {
		t.Fatal(err)
	}
	if strings.Contains(request, required) {
		t.Errorf("a request may leave label out:\n%s", request)
	}
}

func TestFillRefuses(t *testing.T) {
	const widget = "Widget: { x-go-type: models.Widget }"
	field := func(s string) string { return "type Widget struct {\n" + s + "\n}" }
	for name, c := range map[string]struct{ models, want string }{
		"a type models lacks":      {"type Other struct{}", "schema Widget: models has no type Widget"},
		"a typo":                   {field("// @exmaple x\nA int `json:\"a\"`"), "models/models.go:4: // @exmaple means nothing"},
		"a rule in a comment":      {field("// @min 1\nA int `json:\"a\"`"), "a rule goes in the validate tag"},
		"a key with no value":      {field("// @example\nA int `json:\"a\"`"), "// @example needs a value"},
		"an unknown @type":         {field("// @type list\nA int `json:\"a\"`"), "// @type list: use one of string"},
		"a field with no name":     {field("A int"), `models/models.go:4: A has no JSON name: add json:"name", or json:"-"`},
		"a type it can't tell":     {field("A taxid.Type `json:\"a\"`"), "what taxid.Type is in JSON isn't known: say it with // @type"},
		"a type inside itself":     {field("A []Node `json:\"a\"`") + "\ntype Node struct {\nNext []Node `json:\"next\"`\n}", "Node is inside itself"},
		"an embedded foreign type": {field("jwt.Claims"), "jwt.Claims is embedded, and isn't in models"},
	} {
		t.Run(name, func(t *testing.T) {
			_, err := fill(t, c.models, widget)
			if err == nil || !strings.Contains(err.Error(), c.want) {
				t.Errorf("err = %v, want %q", err, c.want)
			}
		})
	}
}
