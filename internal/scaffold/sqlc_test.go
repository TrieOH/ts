package scaffold

import (
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
)

// TestSQLCOverridesGivePlainTypes runs sqlc with the template's sqlc.yaml:
// uuid, timestamptz and a nullable timestamptz come out as the standard
// library's uuid.UUID, time.Time and *time.Time, not pgtype.*.
func TestSQLCOverridesGivePlainTypes(t *testing.T) {
	_, err := exec.LookPath("sqlc")
	if err != nil {
		t.Skip("needs sqlc on PATH")
	}
	root := t.TempDir()
	cfg, err := renderFile("templates/backend/db/sqlc.yaml.tmpl", backendData{})
	if err != nil {
		t.Fatal(err)
	}
	withoutPlugin, _, _ := strings.Cut(string(cfg), "    # DB: the same queries")
	for name, body := range map[string]string{
		// Without the plugin, which is the ts being tested.
		"sqlc.yaml": withoutPlugin,
		"db/migrations/001_create_todos.sql": `-- +goose Up
CREATE TABLE todos (
    id         UUID        PRIMARY KEY DEFAULT gen_random_uuid(),
    owner_id   UUID,
    position   INT         NOT NULL,
    meta       JSONB       NOT NULL,
    created_at TIMESTAMPTZ NOT NULL DEFAULT now(),
    due_at     TIMESTAMPTZ
);
-- +goose Down
DROP TABLE todos;
`,
		"db/queries/todos.sql": "-- name: GetTodo :one\nSELECT * FROM todos WHERE id = @id;\n",
	} {
		p := filepath.Join(root, name)
		err := os.MkdirAll(filepath.Dir(p), 0o750)
		if err != nil {
			t.Fatal(err)
		}
		err = os.WriteFile(p, []byte(body), 0o600)
		if err != nil {
			t.Fatal(err)
		}
	}
	cmd := exec.CommandContext(t.Context(), "sqlc", "generate")
	cmd.Dir = root
	out, err := cmd.CombinedOutput()
	if err != nil {
		t.Fatalf("sqlc generate: %v\n%s", err, out)
	}
	if !strings.Contains(string(cfg), "codegen:\n      - { plugin: \"ts-db\"") {
		t.Errorf("sqlc.yaml doesn't run ts's plugin:\n%s", cfg)
	}
	models, err := os.ReadFile(filepath.Join(root, "internal", "sqlc", "models.go")) //nolint:gosec // test output
	if err != nil {
		t.Fatal(err)
	}
	src := strings.Join(strings.Fields(string(models)), " ")
	for _, want := range []string{`"uuid"`, "ID uuid.UUID", "OwnerID *uuid.UUID", "Position int", "Meta json.RawMessage", "CreatedAt time.Time", "DueAt *time.Time"} {
		if !strings.Contains(src, want) {
			t.Errorf("models.go lacks %q:\n%s", want, models)
		}
	}
	if strings.Contains(src, "pgtype") || strings.Contains(src, "google/uuid") {
		t.Errorf("models.go still uses pgtype or google/uuid:\n%s", models)
	}
}
