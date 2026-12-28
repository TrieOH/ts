package strictmount

import (
	"go/format"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/TrieOH/ts/internal/layout"
)

// The generated file is never formatted after it is written, so the source
// must already be gofmt'd for the Backends' lint to pass.
func TestSourceIsGofmted(t *testing.T) {
	formatted, err := format.Source([]byte(source))
	if err != nil {
		t.Fatalf("source does not parse: %v", err)
	}
	if string(formatted) != source {
		t.Fatalf("source is not gofmt'd; gofmt gives:\n%s", formatted)
	}
}

func TestServerSourceEmbedsEveryFeatureWithHandlers(t *testing.T) {
	dir := t.TempDir()
	write := func(rel, body string) {
		t.Helper()
		p := filepath.Join(dir, rel)
		err := os.MkdirAll(filepath.Dir(p), 0o750)
		if err != nil {
			t.Fatal(err)
		}
		err = os.WriteFile(p, []byte(body), 0o600)
		if err != nil {
			t.Fatal(err)
		}
	}
	write(layout.FeaturesDir+"/api_keys/operations.go", "package api_keys\n\ntype Operations struct{}\n")
	write(layout.HandlersFile("api_keys"), "package server\n")
	write(layout.FeaturesDir+"/webhooks/handlers.go", "package webhooks\n\ntype Handlers struct{}\n")
	write(layout.HandlersFile("webhooks"), "package server\n")
	write(layout.FeaturesDir+"/store/raw.go", "package storefront\n\ntype Handlers struct{}\n")
	write(layout.FeaturesDir+"/crypto/repo.go", "package crypto\n\ntype Repo struct{}\n")
	write(layout.FeaturesDir+"/crypto/handlers_test.go", "package crypto\n\ntype Handlers struct{}\n")

	write(layout.FeaturesDir+"/sweeps/jobs.go", "package sweeps\n\nimport \"github.com/TrieOH/ts/kit/jobs\"\n\nfunc (o *Operations) Jobs() jobs.List { return jobs.List{} }\n")

	features, err := findFeatures("Svc", dir)
	if err != nil {
		t.Fatal(err)
	}
	src, err := serverSource("Svc", features)
	if err != nil {
		t.Fatal(err)
	}
	got := string(src)
	for _, want := range []string{
		`"Svc/internal/features/api_keys"`,
		`storefront "Svc/internal/features/store"`,
		"storeByHand    = storefront.Handlers",
		"webhooksByHand = webhooks.Handlers",
		"type Server struct {\n\t*apiKeysHandlers\n\t*storeByHand\n\t*webhooksHandlers\n\t*webhooksByHand\n\n\tlisters []jobs.Lister\n}",
		"[]jobs.Lister{sweepsOps},",
		"func (s *Server) Jobs() jobs.List {",
		"var _ openapi.StrictServerInterface = (*Server)(nil)",
		"func New(\n\tapiKeysOps *api_keys.Operations,\n\tstoreOps *storefront.Operations,\n\tsweepsOps *sweeps.Operations,\n\twebhooksOps *webhooks.Operations,\n) *Server {",
		"&apiKeysHandlers{ops: apiKeysOps},",
		"storefront.NewHandlers(storeOps),",
		"&webhooksHandlers{ops: webhooksOps},",
		"webhooks.NewHandlers(webhooksOps),",
	} {
		if !strings.Contains(got, want) {
			t.Errorf("generated source lacks %q:\n%s", want, got)
		}
	}
	if strings.Contains(got, "crypto") {
		t.Errorf("a folder without routes was embedded:\n%s", got)
	}
}

// A new Backend has no feature yet: New takes nothing.
func TestServerSourceNoFeatures(t *testing.T) {
	features, err := findFeatures("Svc", filepath.Join(t.TempDir(), "missing"))
	if err != nil {
		t.Fatal(err)
	}
	src, err := serverSource("Svc", features)
	if err != nil {
		t.Fatal(err)
	}
	got := string(src)
	for _, want := range []string{"type Server struct {\n\tlisters []jobs.Lister\n}", "func New() *Server {\n\treturn &Server{\n\t\tlisters: []jobs.Lister{},\n\t}\n}"} {
		if !strings.Contains(got, want) {
			t.Errorf("server.gen.go lacks %q:\n%s", want, got)
		}
	}
}
