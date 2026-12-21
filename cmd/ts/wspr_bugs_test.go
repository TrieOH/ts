package main

import (
	"os"
	"path/filepath"
	"testing"

	"github.com/TrieOH/ts/internal/scaffold"
)

func TestBoolFlagFalse(t *testing.T) {
	c, err := parse([]string{"add", "route", "projects", "POST", "/projects", "--add-query=false", "--cache=false", "-y"})
	if err != nil {
		t.Fatalf("parse failed: %v", err)
	}
	if v, ok := c.bools["add-query"]; !ok || v {
		t.Fatalf("add-query = (%v, %v), want (false, true)", v, ok)
	}
	if v, ok := c.bools["cache"]; !ok || v {
		t.Fatalf("cache = (%v, %v), want (false, true)", v, ok)
	}
	ans := c.routeAnswers(map[string]any{})
	if ans["rQuery"] != "no" {
		t.Fatalf("rQuery = %v, want %q", ans["rQuery"], "no")
	}
	if ans["rCache"] != false {
		t.Fatalf("rCache = %v, want false", ans["rCache"])
	}

	_, err = parse([]string{"add", "route", "--add-query=maybe"})
	if err == nil {
		t.Fatal("expected error for invalid bool flag value")
	}
}

func TestPkgInstallCmdDetectsBun(t *testing.T) {
	dir := t.TempDir()
	err := os.WriteFile(filepath.Join(dir, "bun.lock"), []byte(""), 0o600)
	if err != nil {
		t.Fatal(err)
	}
	sub := filepath.Join(dir, "api", "wspr")
	err = os.MkdirAll(sub, 0o750)
	if err != nil {
		t.Fatal(err)
	}
	if got := pkgInstallCmd(sub); got != "bun install" {
		t.Fatalf("pkgInstallCmd = %q, want %q", got, "bun install")
	}
}

func TestQueryRouteAnswersSecondaryTable(t *testing.T) {
	root := t.TempDir()
	migDir := filepath.Join(root, "db", "migrations")
	err := os.MkdirAll(migDir, 0o750)
	if err != nil {
		t.Fatal(err)
	}
	mig := "-- +goose Up\nCREATE TABLE projects (id UUID PRIMARY KEY);\nCREATE TABLE environments (id UUID PRIMARY KEY);\n-- +goose Down\n"
	err = os.WriteFile(filepath.Join(migDir, "001_init.sql"), []byte(mig), 0o600)
	if err != nil {
		t.Fatal(err)
	}
	info := &scaffold.Info{}

	del := queryRouteAnswers(root, scaffold.Query{Feature: "projects", Name: "DeleteEnvironment"}, info)
	if del.Str("rMethod") != "DELETE" || del.Str("rPath") != "/environments/{environment_id}" {
		t.Fatalf("DeleteEnvironment route = %s %s, want DELETE /environments/{environment_id}", del.Str("rMethod"), del.Str("rPath"))
	}

	get := queryRouteAnswers(root, scaffold.Query{Feature: "projects", Name: "GetEnvironment"}, info)
	if get.Str("rMethod") != "GET" || get.Str("rPath") != "/environments/{environment_id}" || get.Str("rResp") != "Environment" {
		t.Fatalf("GetEnvironment route = %s %s -> %s, want GET /environments/{environment_id} -> Environment", get.Str("rMethod"), get.Str("rPath"), get.Str("rResp"))
	}
}
