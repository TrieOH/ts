package gomodel

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

const valueModels = `
type Cents int64

func (Cents) Rules() string { return "min=0" }

// @ What a shop calls a product.
type SKU string

func (SKU) Rules() string { return "min=2,max=9" }

func (SKU) Validate() error { return nil }

type NewWidget struct {
	Email  values.Email               ` + "`json:\"email\" validate:\"required\"`" + `
	Backup *values.Email              ` + "`json:\"backup\"`" + `
	Slug   values.Slug                ` + "`json:\"slug\" validate:\"required\"`" + `
	Site   values.URL                 ` + "`json:\"site,omitempty\"`" + `
	Logo   patch.Field[values.Image]  ` + "`json:\"logo\"`" + `
	Photos []values.Image             ` + "`json:\"photos\"`" + `
	Secret values.Password            ` + "`json:\"secret\" validate:\"required\"`" + `
	Price  Cents                      ` + "`json:\"price\"`" + `
	Code   SKU                       ` + "`json:\"sku\" validate:\"required\"`" + `
}
`

const wantValues = `NewWidget:
  type: object
  properties:
    email:
      type: string
      format: email
      minLength: 3
      maxLength: 254
    backup:
      type:
        - string
        - "null"
      format: email
      minLength: 3
      maxLength: 254
    slug:
      type: string
      pattern: ^[a-z0-9][a-z0-9_-]{0,37}[a-z0-9]$
      minLength: 1
    site:
      type: string
      format: uri
      maxLength: 2048
    logo:
      type:
        - string
        - "null"
      maxLength: 2048
    photos:
      type: array
      items:
        type: string
        maxLength: 2048
    secret:
      type: string
      format: password
      minLength: 8
      maxLength: 72
    price:
      type: integer
      format: int64
      minimum: 0
    sku:
      type: string
      minLength: 2
      maxLength: 9
      description: What a shop calls a product.
  required:
    - email
    - slug
    - photos
    - secret
    - price
    - sku
  x-go-type: models.NewWidget
`

func TestATypesRulesReachTheSpec(t *testing.T) {
	got, err := fill(t, valueModels, "NewWidget: { x-go-type: models.NewWidget }", "NewWidget")
	if err != nil {
		t.Fatal(err)
	}
	if got != wantValues {
		t.Errorf("got:\n%s\nwant:\n%s", got, wantValues)
	}
}

func TestRulesThatNeedRunningAreRefused(t *testing.T) {
	for name, code := range map[string]string{
		"computed":   `func (SKU) Rules() string { return "min=" + "2" }`,
		"several":    `func (SKU) Rules() string { r := "min=2"; return r }`,
		"on pointer": `func (*SKU) Rules() string { return "min=2" }`,
	} {
		_, err := read(t, "type SKU string\n\n"+code)
		if err == nil || !strings.Contains(err.Error(), "models/models.go:") {
			t.Errorf("%s: %v, want an error that says where", name, err)
		}
	}
}

func read(t *testing.T, models string) (*Models, error) {
	t.Helper()
	dir := t.TempDir()
	err := os.WriteFile(filepath.Join(dir, "models.go"), []byte("package models\n\n"+models+"\n"), 0o600)
	if err != nil {
		t.Fatal(err)
	}
	return Read(dir)
}
