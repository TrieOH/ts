package status

import (
	"os"
	"path/filepath"
	"slices"
	"testing"
)

func TestStatusBatchQueriesAndConstraints(t *testing.T) {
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

	// Bug 6: :batchexec query generated in gen/db/batch.go (not *.sql.go), plus db.go WithTx.
	mustWrite("db/queries/answers.sql", "-- name: BatchUpsertAnswers :batchexec\nINSERT INTO answers (id) VALUES (@id);\n")
	mustWrite("gen/db/batch.go", "package db\nfunc (q *Queries) BatchUpsertAnswers() {}\n")
	mustWrite("gen/db/db.go", "package db\nfunc (q *Queries) WithTx() *Queries { return q }\n")
	mustWrite("internal/features/answers/repo.go", "package answers\nfunc call(q any) { _ = q.BatchUpsertAnswers }\n")

	if ungen := ungeneratedQueries(root); len(ungen) != 0 {
		t.Fatalf("expected :batchexec in batch.go to count as generated, got ungenerated=%v", ungen)
	}
	unused, err := unusedQueries(root)
	if err != nil {
		t.Fatal(err)
	}
	if len(unused) != 0 {
		t.Fatalf("expected no unused queries (and WithTx ignored), got unused=%v", unused)
	}

	// Bug 7: words in SQL comments after "constraint" must not be treated as constraint names.
	// Bug 8: constraints dropped by a later migration must be removed from unmappedConstraints.
	mustWrite("db/migrations/001_init.sql", `-- +goose Up
-- Drop the constraint before altering the table
/* Another constraint inside a block comment */
CREATE TABLE items (
    id UUID PRIMARY KEY,
    CONSTRAINT items_old_unique UNIQUE (id),
    CONSTRAINT items_kept_unique UNIQUE (id)
);
-- +goose Down
DROP TABLE items;
`)
	mustWrite("db/migrations/002_drop_old.sql", `-- +goose Up
ALTER TABLE items DROP CONSTRAINT IF EXISTS items_old_unique;
-- +goose Down
`)
	// Bug 8b: constraints belonging to a table dropped via DROP TABLE must also be removed.
	mustWrite("db/migrations/003_capabilities.sql", `-- +goose Up
CREATE TABLE capabilities (
    id UUID PRIMARY KEY,
    CONSTRAINT uniq_capability_per_scope UNIQUE (id)
);
-- +goose Down
DROP TABLE capabilities;
`)
	mustWrite("db/migrations/004_drop_capabilities.sql", `-- +goose Up
DROP TABLE IF EXISTS capabilities CASCADE;
-- +goose Down
`)

	unmapped, err := unmappedConstraints(root)
	if err != nil {
		t.Fatal(err)
	}
	if !slices.Equal(unmapped, []string{"items_kept_unique"}) {
		t.Fatalf("unmappedConstraints = %v, want [items_kept_unique]", unmapped)
	}
}
