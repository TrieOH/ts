package main

import (
	"os"
	"path/filepath"
	"slices"
	"testing"
)

// ts jobs run gives the backend its .env, and what the terminal has wins.
func TestDotenv(t *testing.T) {
	t.Setenv("TS_TEST_SET", "terminal")
	path := filepath.Join(t.TempDir(), ".env")
	err := os.WriteFile(path, []byte(`# comment
TS_TEST_SET=file
PLAIN=a=b   # why
export QUOTED="x # y" # why
SINGLE='z'
EMPTY=
UNSET=      # [optional]
not a line
`), 0o600)
	if err != nil {
		t.Fatal(err)
	}
	got, err := dotenv(path)
	want := []string{"PLAIN=a=b", "QUOTED=x # y", "SINGLE=z", "EMPTY=", "UNSET="}
	if err != nil || !slices.Equal(got, want) {
		t.Errorf("dotenv = %q (%v), want %q", got, err, want)
	}
	got, err = dotenv(path + ".nope")
	if err != nil || got != nil {
		t.Errorf("a missing .env: %q, %v", got, err)
	}
}
