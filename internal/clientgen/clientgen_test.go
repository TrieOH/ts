package clientgen

import (
	"strings"
	"testing"

	"github.com/getkin/kin-openapi/openapi3"
)

const spec = `
openapi: 3.1.0
info: {title: Forms, version: "1"}
paths:
  /health:
    get: {operationId: getHealth, responses: {200: {description: ok}}}
  /forms:
    get:
      operationId: listForms
      parameters: [{name: limit, in: query, schema: {type: integer}}]
      responses:
        200: {description: ok, content: {application/json: {schema: {type: object, properties: {items: {type: array, items: {$ref: '#/components/schemas/Form'}}}}}}}
    post:
      operationId: createForm
      requestBody: {content: {application/json: {schema: {$ref: '#/components/schemas/NewForm'}}}}
      responses:
        201: {description: ok, content: {application/json: {schema: {$ref: '#/components/schemas/Form'}}}}
        409: {description: taken}
  /forms/{form_id}/files/{name}:
    parameters:
      - {name: form_id, in: path, required: true, schema: {type: string, format: uuid}}
      - {name: name, in: path, required: true, schema: {type: string}}
    get:
      operationId: getFile
      parameters: [{name: size, in: query, schema: {type: integer}}]
      responses:
        200: {description: ok, content: {application/json: {schema: {$ref: '#/components/schemas/Form'}}}}
        204: {description: none}
    delete:
      operationId: deleteFile
      parameters: [{name: X-Reason, in: header, required: true, schema: {type: string}}]
      responses: {204: {description: gone}}
  /forms.csv:
    get:
      operationId: exportForms
      responses: {200: {description: ok, content: {text/csv: {schema: {type: string}}}}}
components:
  schemas:
    Form: {type: object, x-go-type: models.Form, x-go-type-import: {path: Informd/models}}
    NewForm:
      type: object
      description: A form to make.
      required: [name, closes_at]
      properties:
        name: {type: string, description: What people see.}
        closes_at: {type: [string, "null"], format: date-time}
        owner_ids: {type: array, items: {type: string, format: uuid}}
        pages: {type: array, items: {$ref: '#/components/schemas/NewForm'}}
        theme: {type: object, properties: {dark: {type: boolean}}}
`

func TestSource(t *testing.T) {
	loaded, err := openapi3.NewLoader().LoadFromData([]byte(spec))
	if err != nil {
		t.Fatal(err)
	}
	src, err := source(loaded, []string{"getHealth"})
	if err != nil {
		t.Fatal(err)
	}
	got := string(src)
	for _, want := range []string{
		"package client\n",
		`"Informd/models"`,
		"func (c *Client) ListForms(params ...ListFormsParams) ([]models.Form, *testclient.Problem) {\n\tc.TB.Helper()\n" +
			"\treturn c.Call(\"GET\", \"/forms\"+testclient.Query(params...), nil).Want(200).Items[models.Form]()\n}",
		"func (c *Client) CreateForm(body NewForm) (models.Form, *testclient.Problem) {\n\tc.TB.Helper()\n" +
			"\treturn c.Call(\"POST\", \"/forms\", body).Want(201).Model[models.Form]()\n}",
		// With several statuses, they are the one optional argument.
		"func (c *Client) GetFile(formID uuid.UUID, name string, params GetFileParams, status ...int) (models.Form, *testclient.Problem) {\n\tc.TB.Helper()\n" +
			"\treturn c.Call(\"GET\", \"/forms/\"+formID.String()+\"/files/\"+url.PathEscape(name)+testclient.Query(params), nil).WantOneOf(status, 200, 204).Model[models.Form]()\n}",
		"func (c *Client) DeleteFile(formID uuid.UUID, name string, xReason string) *testclient.Problem {\n\tc.TB.Helper()\n" +
			"\treturn c.With(\"X-Reason\", xReason).Call(\"DELETE\", ",
		"// ListFormsParams are the query of ListForms.\ntype ListFormsParams struct {\n\tLimit *int `form:\"limit,omitempty\"`\n}",
		"// A form to make.\ntype NewForm struct {\n\tClosesAt *time.Time `json:\"closes_at\"`\n\t// What people see.\n" +
			"\tName     string        `json:\"name\"`\n\tOwnerIDs *[]uuid.UUID  `json:\"owner_ids,omitempty\"`\n\tPages    *[]NewForm    `json:\"pages,omitempty\"`\n\tTheme    *NewFormTheme `json:\"theme,omitempty\"`\n}",
		"type NewFormTheme struct {\n\tDark *bool `json:\"dark,omitempty\"`\n}",
		"func (c *Client) ExportForms() (string, *testclient.Problem) {\n\tc.TB.Helper()\n\treturn c.Call(\"GET\", \"/forms.csv\", nil).Want(200).Text()\n}",
	} {
		if !strings.Contains(got, want) {
			t.Errorf("the client lacks:\n%s\n\ngot:\n%s", want, got)
		}
	}
	if strings.Contains(got, "GetHealth") {
		t.Error("it has an operation it was told to leave out")
	}
	if strings.Contains(got, "openapi.") {
		t.Error("it has a type of gen/openapi")
	}
}

func TestSourceRefusesTwoTypesWithOneName(t *testing.T) {
	loaded, err := openapi3.NewLoader().LoadFromData([]byte(strings.ReplaceAll(spec, "NewForm", "Client")))
	if err != nil {
		t.Fatal(err)
	}
	_, err = source(loaded, nil)
	if err == nil || !strings.Contains(err.Error(), "two types would be called Client") {
		t.Fatalf("got %v", err)
	}
}

func TestArgName(t *testing.T) {
	for name, want := range map[string]string{
		"project_id": "projectID", "id": "id", "X-Reason": "xReason", "type": "typeParam", "status": "statusParam", "kind": "kind",
	} {
		if got := argName(name); got != want {
			t.Errorf("%s: %s, want %s", name, got, want)
		}
	}
}
