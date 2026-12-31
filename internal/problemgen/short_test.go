package problemgen

import (
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"testing"

	"go.yaml.in/yaml/v3"
)

const shortSchemas = `
components:
  schemas:
    PayInput: { type: object, properties: { amount: { type: integer } } }
    Slip: { type: object, properties: { id: { type: string } } }
`

const longPay = `paths:
  /pay:
    post:
      operationId: pay
      summary: Pay it
      requestBody:
        required: true
        content:
          application/json:
            schema: { $ref: '#/components/schemas/PayInput' }
      responses:
        '201':
          description: Pay it
          content:
            application/json:
              schema: { $ref: '#/components/schemas/Slip' }
        '204': { description: Pay it }
    get:
      operationId: listPay
      summary: List them
      responses:
        '200':
          description: List them
          content:
            application/json:
              schema:
                type: object
                required: [items]
                properties:
                  items:
                    type: array
                    items: { $ref: '#/components/schemas/Slip' }
` + shortSchemas

const shortPay = `paths:
  /pay:
    post:
      operationId: pay
      summary: Pay it
      requestBody: !body PayInput
      responses:
        201: !json Slip
        204: !empty
    get:
      operationId: listPay
      summary: List them
      responses:
        200: !list Slip
` + shortSchemas

// A marker is only a shorter way to write the block: clients get the same.
func TestMarkersAreTheirBlocks(t *testing.T) {
	bundles := map[string]any{}
	for name, spec := range map[string]string{"long": longPay, "short": shortPay} {
		specPath := fixture(t, ownProblems, featureRoot)
		writeFeature(t, specPath, spec)
		bundled, _ := generate(t, specPath)
		bundles[name] = bundled
	}
	if !reflect.DeepEqual(bundles["long"], bundles["short"]) {
		long, _ := yaml.Marshal(bundles["long"])
		short, _ := yaml.Marshal(bundles["short"])
		t.Errorf("long:\n%s\nshort:\n%s", long, short)
	}
}

// Both forms can be in one route.
func TestAMarkerNextToABlock(t *testing.T) {
	specPath := fixture(t, ownProblems, featureRoot)
	writeFeature(t, specPath, `paths:
  /pay:
    get:
      operationId: exportPay
      responses:
        200:
          description: A file
          content: { text/csv: { schema: { type: string } } }
        204: !empty
`)
	bundled, _ := generate(t, specPath)
	op := dig(t, bundled, "paths", "/pay", "get", "responses")
	if got := dig(t, op, "200", "content", "text/csv", "schema", "type"); got != "string" {
		t.Errorf("the block changed: %v", got)
	}
	if got := dig(t, op, "204", "description"); got != "No Content" {
		t.Errorf("without a summary, an answer reads %v", got)
	}
}

func TestMarkersRefused(t *testing.T) {
	for name, c := range map[string]struct{ op, want string }{
		"misspelled":              {"responses: { 200: !jsn Slip }", "POST /pay: responses 200: !jsn means nothing here"},
		"unknown schema":          {"responses: { 200: !json Nope }", "!json Nope: no spec declares a schema Nope"},
		"no schema":               {"responses: { 200: !list }", "!list needs the name of a schema"},
		"a list of names":         {"responses: { 200: !json [Slip] }", "!json needs the name of a schema"},
		"empty with a schema":     {"responses: { 204: !empty Slip }", "!empty takes no type, and has Slip"},
		"an answer as a body":     {"requestBody: !json PayInput\n      responses: { 204: !empty }", "requestBody: !json means nothing here"},
		"a body as an answer":     {"responses: { 200: !body Slip }", "responses 200: !body means nothing here"},
		"somewhere else":          {"summary: !json Slip\n      responses: { 204: !empty }", "!json means nothing here"},
		"deep in a normal answer": {"responses: { 200: { description: ok, content: !json Slip } }", "!json means nothing here"},
	} {
		t.Run(name, func(t *testing.T) {
			specPath := fixture(t, ownProblems, featureRoot)
			writeFeature(t, specPath, "paths:\n  /pay:\n    post:\n      operationId: pay\n      "+c.op+"\n"+shortSchemas)
			dir := filepath.Dir(specPath)
			err := Run(specPath, filepath.Join(dir, "out.yml"), filepath.Join(dir, "p", "problems.gen.go"))
			if err == nil || !strings.Contains(err.Error(), c.want) {
				t.Errorf("err = %v, want %q", err, c.want)
			}
		})
	}
}

const pathSchemas = `
components:
  parameters:
    Kind: { name: kind, in: path, required: true, schema: { type: string } }
    Page: { name: page, in: query, schema: { type: integer } }
`

// !path is the URL's own parameters, in the place it has among the others.
func TestPathMarker(t *testing.T) {
	const url = "/shops/{shop_id}/kinds/{kind}/slips/{slip_id}:pay"
	long := `[{ name: shop_id, in: path, required: true, description: Shop ID., schema: { type: string, format: uuid, x-go-type: uuid.UUID, x-go-type-import: { path: uuid } } },
        { $ref: '#/components/parameters/Kind' }, { name: slip_id, in: path, required: true, schema: { type: integer } }]`
	slip := "{ name: slip_id, in: path, required: true, schema: { type: integer } }"
	bundles := make([]any, 0, 2)
	for _, params := range []string{long, "[!path , " + slip + "]"} {
		specPath := fixture(t, ownProblems, featureRoot)
		writeFeature(t, specPath, "paths:\n  "+url+":\n    post:\n      operationId: pay\n      parameters: "+params+"\n      responses: { 204: !empty }\n"+pathSchemas)
		bundled, _ := generate(t, specPath)
		bundles = append(bundles, bundled)
	}
	if !reflect.DeepEqual(bundles[0], bundles[1]) {
		long, _ := yaml.Marshal(bundles[0])
		short, _ := yaml.Marshal(bundles[1])
		t.Errorf("long:\n%s\nshort:\n%s", long, short)
	}
}

func TestPathMarkerRefused(t *testing.T) {
	for name, c := range map[string]struct{ url, params, want string }{
		"left out":              {"/shops/{shop_id}", "[]", "POST /shops/{shop_id}: nothing declares {shop_id}: add parameters: !path"},
		"nothing to add":        {"/shops", "!path", "!path has nothing to add"},
		"twice":                 {"/shops/{shop_id}", "[!path , !path ]", "!path means nothing here"},
		"with a name":           {"/shops/{shop_id}", "!path shop_id", "!path takes no name"},
		"not an id":             {"/shops/{slug}", "!path", "no spec declares {slug}"},
		"declared twice":        {"/kinds/{kind}", "!path", "Kind, OtherKind all declare {kind}"},
		"another marker":        {"/shops/{shop_id}", "!json Shop", "nothing declares {shop_id}"},
		"in a normal parameter": {"/shops", "[{ name: a, in: query, schema: !path }]", "!path means nothing here"},
	} {
		t.Run(name, func(t *testing.T) {
			specPath := fixture(t, ownProblems, featureRoot)
			writeFeature(t, specPath, "paths:\n  "+c.url+":\n    post:\n      operationId: pay\n      parameters: "+c.params+"\n      responses: { 204: !empty }\n"+
				pathSchemas+"    OtherKind: { name: kind, in: path, required: true, schema: { type: string } }\n")
			dir := filepath.Dir(specPath)
			err := Run(specPath, filepath.Join(dir, "out.yml"), filepath.Join(dir, "p", "problems.gen.go"))
			if err == nil || !strings.Contains(err.Error(), c.want) {
				t.Errorf("err = %v, want %q", err, c.want)
			}
		})
	}
}

// Two features can name different parameters alike.
func TestPathMarkerTakesItsOwnFeaturesParameter(t *testing.T) {
	specPath := fixture(t, ownProblems, featureRoot)
	kind := func(name, typ string) string {
		return "paths:\n  /" + name + "/{kind}:\n    get: { operationId: " + name + ", parameters: !path , responses: { 204: !empty } }\n" +
			"components: { parameters: { " + name + ": { name: kind, in: path, required: true, schema: { type: " + typ + " } } } }\n"
	}
	writeFeature(t, specPath, kind("Pay", "string"))
	other := filepath.Join(filepath.Dir(specPath), "internal/features/other/spec.yml")
	err := os.MkdirAll(filepath.Dir(other), 0o750)
	if err != nil {
		t.Fatal(err)
	}
	err = os.WriteFile(other, []byte(kind("Other", "integer")), 0o600)
	if err != nil {
		t.Fatal(err)
	}
	bundled, _ := generate(t, specPath)
	for url, want := range map[string]string{"/Pay/{kind}": "Pay", "/Other/{kind}": "Other"} {
		params, _ := dig(t, bundled, "paths", url, "get", "parameters").([]any)
		if len(params) != 1 || !reflect.DeepEqual(params[0], map[string]any{"$ref": "#/components/parameters/" + want}) {
			t.Errorf("%s has %v, want %s", url, params, want)
		}
	}
}
