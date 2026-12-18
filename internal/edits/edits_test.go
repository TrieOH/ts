package edits

import (
	"os"
	"path/filepath"
	"testing"
)

func TestUnified(t *testing.T) {
	old := "a\nb\nc\nd\ne\nf\ng\nh\ni\nj\nl\nm\n"
	next := "a\nb\nc\nD\ne\nf\ng\nh\ni\nj\nl\nm\nk\n"
	want := `--- a/x
+++ b/x
@@ -1,7 +1,7 @@
 a
 b
 c
-d
+D
 e
 f
 g
@@ -10,3 +10,4 @@
 j
 l
 m
+k
`
	if got := Unified("a/x", "b/x", old, next); got != want {
		t.Errorf("got:\n%s\nwant:\n%s", got, want)
	}
	if Unified("a", "b", "same\n", "same\n") != "" {
		t.Error("equal files have no diff")
	}
}

func TestApplyCreatesNewFilesAndPreservesMode(t *testing.T) {
	dir := t.TempDir()
	existing := filepath.Join(dir, "existing.go")
	err := os.WriteFile(existing, []byte("old\n"), 0o600)
	if err != nil {
		t.Fatal(err)
	}
	created := filepath.Join(dir, "sub", "new.go")

	err = Apply([]File{
		{Path: existing, Old: []byte("old\n"), New: []byte("updated\n")},
		{Path: created, New: []byte("package sub\n")},
	})
	if err != nil {
		t.Fatalf("Apply: %v", err)
	}

	gotExisting, err := os.ReadFile(existing) //nolint:gosec // test temp dir
	if err != nil || string(gotExisting) != "updated\n" {
		t.Fatalf("existing = %q, err = %v", gotExisting, err)
	}
	info, err := os.Stat(existing)
	if err != nil {
		t.Fatal(err)
	}
	if info.Mode().Perm() != 0o600 {
		t.Errorf("existing mode = %o, want 600", info.Mode().Perm())
	}

	gotCreated, err := os.ReadFile(created) //nolint:gosec // test temp dir
	if err != nil || string(gotCreated) != "package sub\n" {
		t.Fatalf("created = %q, err = %v", gotCreated, err)
	}
}
