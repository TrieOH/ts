package postgres

import (
	"slices"
	"testing"
	"testing/fstest"
)

func TestPending(t *testing.T) {
	fsys := fstest.MapFS{
		"migrations/001_create_todos.sql":     {},
		"migrations/002_add_todo_details.sql": {},
		"migrations/010_add_todo_owner.sql":   {},
		"migrations/.gitkeep":                 {},
		"migrations/003_not_a_migration.txt":  {},
	}
	got, err := Pending(fsys, 1)
	if err != nil {
		t.Fatal(err)
	}
	if want := []string{"002_add_todo_details", "010_add_todo_owner"}; !slices.Equal(got, want) {
		t.Errorf("Pending(1) = %v, want %v", got, want)
	}
	got, _ = Pending(fsys, 10)
	if len(got) != 0 {
		t.Errorf("Pending(10) = %v, want none", got)
	}
}
