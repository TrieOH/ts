package problemgen

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestCustomAuthDoesNotImportIdentityX(t *testing.T) {
	root := t.TempDir()
	mustWrite := func(rel, content string) {
		p := filepath.Join(root, rel)
		err := os.MkdirAll(filepath.Dir(p), 0o750)
		if err != nil {
			t.Fatal(err)
		}
		err = os.WriteFile(p, []byte(content), 0o600)
		if err != nil {
			t.Fatal(err)
		}
	}

	mustWrite("go.mod", "module wspr\n\ngo 1.27\n")
	mustWrite("cmd/wspr/main.go", "package main\nfunc main() { backend.Run() }\n")
	mustWrite("problems.yml", `components:
  schemas:
    Unauthenticated:
      x-problem:
        slug: unauthenticated
        status: 401
        title: Unauthenticated
        description: Missing credentials.
`)
	mustWrite("api-spec.yml", `openapi: 3.1.0
info:
  title: Wspr
  version: 0.0.0-dev
x-before-handler:
  schemes:
    bearerAuth: [unauthenticated]
paths:
  /health:
    get:
      operationId: getHealth
      security: []
      responses:
        '200':
          description: ok
components:
  securitySchemes:
    bearerAuth:
      type: http
      scheme: bearer
  schemas: {}
`)

	specOut := filepath.Join(root, "gen/api-spec.yml")
	goOut := filepath.Join(root, "internal", "problems", "problems.gen.go")
	err := os.MkdirAll(filepath.Dir(goOut), 0o750)
	if err != nil {
		t.Fatal(err)
	}
	err = Run(filepath.Join(root, "api-spec.yml"), specOut, goOut)
	if err != nil {
		t.Fatalf("problemgen.Run: %v", err)
	}
	got, err := os.ReadFile(goOut) //nolint:gosec // test output
	if err != nil {
		t.Fatal(err)
	}
	s := string(got)
	if strings.Contains(s, "kit/backend/identityx") || strings.Contains(s, "sdk/go/IdentityX") {
		t.Fatalf("custom-auth backend should not import identityx in problems.gen.go:\n%s", s)
	}
	if !strings.Contains(s, "httpserver.ErrMissingBearer") {
		t.Fatalf("custom-auth backend should still map httpserver.ErrMissingBearer:\n%s", s)
	}

	// With the module, which is in app.go and not in main.go.
	mustWrite("internal/app/app.go", "package app\nfunc New() backend.App { return backend.App{Modules: []backend.Module{identityx.Module(cfg)}} }\n")
	err = Run(filepath.Join(root, "api-spec.yml"), specOut, goOut)
	if err != nil && !strings.Contains(err.Error(), "invalid-token") {
		t.Fatalf("problemgen.Run: %v", err)
	}
	got, err = os.ReadFile(goOut) //nolint:gosec // test output
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(string(got), "sdk/go/IdentityX") {
		t.Errorf("the mapper doesn't know IdentityX's errors:\n%s", got)
	}
}
