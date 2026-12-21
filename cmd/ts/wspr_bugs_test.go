package main

import (
	"os"
	"path/filepath"
	"testing"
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
