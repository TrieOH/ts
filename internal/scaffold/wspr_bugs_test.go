package scaffold

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func newTestBackend(t *testing.T) string {
	t.Helper()
	appDir := filepath.Join(t.TempDir(), "app")
	_, err := NewApp(appDir, "", "wspr")
	if err != nil {
		t.Fatal(err)
	}
	w, err := FindWorkspace(appDir)
	if err != nil {
		t.Fatal(err)
	}
	root := filepath.Join(appDir, "api", "wspr")
	_, err = NewBackend(w, root, BackendOptions{Name: "wspr", Module: "wspr", Parts: Parts{DB: true, Problems: true}})
	if err != nil {
		t.Fatal(err)
	}
	return root
}

func TestSecondBinaryInCmdAndCustomAuthNotIDX(t *testing.T) {
	root := newTestBackend(t)
	// Add a second companion CLI binary under cmd/wspr-cli.
	cliDir := filepath.Join(root, "cmd", "wspr-cli")
	err := os.MkdirAll(cliDir, 0o750)
	if err != nil {
		t.Fatal(err)
	}
	err = os.WriteFile(filepath.Join(cliDir, "main.go"), []byte("package main\nfunc main() {}\n"), 0o600)
	if err != nil {
		t.Fatal(err)
	}

	// Add custom securitySchemes to api-spec.yml WITHOUT identityx.Module in main.go.
	specPath := filepath.Join(root, "api-spec.yml")
	specBytes, err := os.ReadFile(specPath) //nolint:gosec // test fixture
	if err != nil {
		t.Fatal(err)
	}
	specWithCustomAuth := strings.Replace(string(specBytes), "components:\n  schemas: {}", "components:\n  securitySchemes:\n    bearerAuth:\n      type: http\n      scheme: bearer\n  schemas: {}", 1)
	err = os.WriteFile(specPath, []byte(specWithCustomAuth), 0o600) //nolint:gosec // test fixture
	if err != nil {
		t.Fatal(err)
	}

	// Bug 1 + Bug 4: DetectParts must succeed with 2 binaries in cmd/ and must NOT treat custom securitySchemes as IdentityX auth.
	parts, err := DetectParts(root)
	if err != nil {
		t.Fatalf("DetectParts with second binary failed: %v", err)
	}
	if parts.Auth {
		t.Fatal("DetectParts set Auth=true for custom securitySchemes without identityx.Module")
	}

	// Bug 1 + Bug 4: AddPart(cloudflare) must succeed and omit IDENTITY_X_URL from wrangler.jsonc.
	_, err = AddPart(root, "cloudflare")
	if err != nil {
		t.Fatalf("AddPart(cloudflare) with second binary failed: %v", err)
	}
	wrangler, err := os.ReadFile(filepath.Join(root, "cloudflare", "wrangler.jsonc")) //nolint:gosec // test fixture
	if err != nil {
		t.Fatal(err)
	}
	if strings.Contains(string(wrangler), "IDENTITY_X_URL") {
		t.Fatalf("wrangler.jsonc should not contain IDENTITY_X_URL when IdentityX auth is off:\n%s", string(wrangler))
	}
}

func TestAddSchemaDoesNotDuplicateExistingModel(t *testing.T) {
	root := newTestBackend(t)
	_, err := AddFeature(root, "projects")
	if err != nil {
		t.Fatal(err)
	}
	modelsPath := filepath.Join(root, "models", "projects.go")
	orig := "package models\n\ntype Project struct{ ID string }\n\ntype CreateProjectInput struct{ Slug string }\n"
	err = os.WriteFile(modelsPath, []byte(orig), 0o600)
	if err != nil {
		t.Fatal(err)
	}

	_, err = AddSchema(root, "projects", "CreateProjectInput", "Body of createProject.")
	if err != nil {
		t.Fatalf("AddSchema failed: %v", err)
	}
	got, err := os.ReadFile(modelsPath) //nolint:gosec // test fixture
	if err != nil {
		t.Fatal(err)
	}
	if strings.Count(string(got), "type CreateProjectInput") != 1 {
		t.Fatalf("expected CreateProjectInput to appear once, got:\n%s", string(got))
	}
}

func TestAddQueryResolvesSecondaryTable(t *testing.T) {
	root := newTestBackend(t)
	_, err := AddFeature(root, "projects")
	if err != nil {
		t.Fatal(err)
	}
	mig := `-- +goose Up
CREATE TABLE projects (id UUID PRIMARY KEY);
CREATE TABLE environments (id UUID PRIMARY KEY, project_id UUID NOT NULL);
-- +goose Down
DROP TABLE environments;
DROP TABLE projects;
`
	err = os.WriteFile(filepath.Join(root, "db", "migrations", "001_create_projects.sql"), []byte(mig), 0o600)
	if err != nil {
		t.Fatal(err)
	}

	_, err = AddQuery(root, Query{Feature: "projects", Name: "ListEnvironments"})
	if err != nil {
		t.Fatalf("AddQuery ListEnvironments: %v", err)
	}
	sqlBytes, _ := os.ReadFile(filepath.Join(root, "db", "queries", "projects.sql")) //nolint:gosec // test fixture
	if !strings.Contains(string(sqlBytes), "SELECT * FROM environments ORDER BY id;") {
		t.Fatalf("expected query on environments table, got:\n%s", string(sqlBytes))
	}
	portBytes, _ := os.ReadFile(filepath.Join(root, "ports", "projects.go")) //nolint:gosec // test fixture
	if !strings.Contains(string(portBytes), "ListEnvironments(ctx context.Context) ([]models.Environment, error)") {
		t.Fatalf("expected port method returning []models.Environment, got:\n%s", string(portBytes))
	}

	// Explicit --table override
	_, err = AddQuery(root, Query{Feature: "projects", Name: "ListCustomRows", Table: "environments"})
	if err != nil {
		t.Fatalf("AddQuery with explicit Table: %v", err)
	}
	sqlBytes, _ = os.ReadFile(filepath.Join(root, "db", "queries", "projects.sql")) //nolint:gosec // test fixture
	if !strings.Contains(string(sqlBytes), "-- name: ListCustomRows :many\nSELECT * FROM environments ORDER BY id;") {
		t.Fatalf("expected explicit Table override, got:\n%s", string(sqlBytes))
	}
}
