package scaffold

import (
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/TrieOH/ts/internal/layout"
)

const serverGen = `package app

import (
	"Svc/internal/features/alpha"
	"Svc/internal/features/beta"
	gam "Svc/internal/features/gamma"
)

func newServer(
	alpha *alpha.Handlers,
	beta *beta.Handlers,
	gamma *gam.Handlers,
) *server {
	return nil
}
`

func wireRoot(t *testing.T, build string) string {
	t.Helper()
	root := t.TempDir()
	put := func(rel, body string) {
		p := filepath.Join(root, rel)
		err := os.MkdirAll(filepath.Dir(p), 0o750)
		if err != nil {
			t.Fatal(err)
		}
		err = os.WriteFile(p, []byte(body), 0o600)
		if err != nil {
			t.Fatal(err)
		}
	}
	put(filepath.Join(layout.AppDir, "server.gen.go"), serverGen)
	put(filepath.Join(layout.AppDir, "build.go"), build)
	put(filepath.Join(layout.FeaturesDir, "beta", "operations.go"), "package beta\n\ntype Deps struct {\n\tBetas ports.BetaRepo\n}\n")
	put(filepath.Join(layout.FeaturesDir, "beta", "repo.go"), "package beta\n\nfunc NewRepo(q *sqlc.Queries) *Repo { return nil }\n")
	return root
}

func TestWireInsertsInFolderOrder(t *testing.T) {
	root := wireRoot(t, `package app

import (
	"Svc/internal/features/alpha"
	gam "Svc/internal/features/gamma"
	"Svc/internal/sqlc"
)

func Build() {
	q := sqlc.New(nil)
	srv := newServer(
		alpha.NewHandlers(alpha.New(alpha.Deps{})),
		gam.NewHandlers(gam.New(gam.Deps{})),
	)
	_ = srv
}
`)
	wired, err := Wire(root)
	if err != nil {
		t.Fatal(err)
	}
	if len(wired) != 1 || wired[0] != "beta" {
		t.Errorf("wired %v, want [beta]", wired)
	}
	got, err := os.ReadFile(filepath.Join(root, layout.AppDir, "build.go")) //nolint:gosec // the test's own file
	if err != nil {
		t.Fatal(err)
	}
	for _, want := range []string{
		"\t\talpha.NewHandlers(alpha.New(alpha.Deps{})),\n\t\tbeta.NewHandlers(beta.New(beta.Deps{Betas: beta.NewRepo(q)})),\n\t\tgam.NewHandlers(",
		"\t\"Svc/internal/features/beta\"\n",
	} {
		if !strings.Contains(string(got), want) {
			t.Errorf("build.go lacks %q:\n%s", want, got)
		}
	}
	again, err := Wire(root)
	if err != nil || len(again) != 0 {
		t.Errorf("a second Wire changed something: %v, %v", again, err)
	}
}

func TestWireByHandWhenTheCallIsOnOneLine(t *testing.T) {
	root := wireRoot(t, `package app

func Build() { _ = newServer(alpha.NewHandlers(nil), gam.NewHandlers(nil)) }
`)
	_, err := Wire(root)
	if !errors.Is(err, ErrWireByHand) || !strings.Contains(err.Error(), "beta.NewHandlers(beta.New(beta.Deps{}))") {
		t.Fatalf("got %v", err)
	}
}

func TestAddFeatureWithoutParts(t *testing.T) {
	root := t.TempDir()
	err := os.WriteFile(filepath.Join(root, "go.mod"), []byte("module Svc\n"), 0o600)
	if err != nil {
		t.Fatal(err)
	}
	files, err := AddFeature(root, "api_keys")
	if err != nil {
		t.Fatal(err)
	}
	if len(files) != 3 {
		t.Errorf("wrote %v, want spec, operations and model (the fake-port test comes with db)", files)
	}
	ops, err := os.ReadFile(filepath.Join(root, layout.FeaturesDir, "api_keys", "operations.go")) //nolint:gosec // the test's own file
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(string(ops), "package api_keys\n\ntype Deps struct{}\n") {
		t.Errorf("operations.go:\n%s", ops)
	}
	spec, err := os.ReadFile(filepath.Join(root, layout.FeaturesDir, "api_keys", layout.FeatureSpec)) //nolint:gosec // the test's own file
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(string(spec), "    ApiKey:\n      x-go-type: models.ApiKey\n") || !strings.Contains(string(spec), "An api key.") {
		t.Errorf("spec.yml:\n%s", spec)
	}
	_, err = AddFeature(root, "api_keys")
	if err == nil {
		t.Error("the same feature was written twice")
	}
}

// A new Backend's Build calls newServer() and has no q: the first feature
// with a repo opens the call and brings q along.
func TestWireOpensAnEmptyCallAndAddsQ(t *testing.T) {
	root := wireRoot(t, `package app

import "Svc/internal/openapi"

func Build(d *backend.Deps) {
	srv := newServer()
	openapi.Mount(srv)
}
`)
	err := os.MkdirAll(filepath.Join(root, layout.DBDir), 0o750)
	if err != nil {
		t.Fatal(err)
	}
	err = os.WriteFile(filepath.Join(root, "go.mod"), []byte("module Svc\n"), 0o600)
	if err != nil {
		t.Fatal(err)
	}
	wired, err := Wire(root)
	if err != nil {
		t.Fatal(err)
	}
	if len(wired) != 3 {
		t.Errorf("wired %v, want all three", wired)
	}
	got, err := os.ReadFile(filepath.Join(root, layout.AppDir, "build.go")) //nolint:gosec // the test's own file
	if err != nil {
		t.Fatal(err)
	}
	for _, want := range []string{
		"\tq := sqlc.New(d.DB)\n\tsrv := newServer(\n\t\talpha.NewHandlers(alpha.New(alpha.Deps{})),\n\t\tbeta.NewHandlers(beta.New(beta.Deps{Betas: beta.NewRepo(q)})),\n\t\tgam.NewHandlers(gam.New(gam.Deps{})),\n\t)\n\topenapi.Mount(srv)",
		"\t\"Svc/internal/sqlc\"\n",
	} {
		if !strings.Contains(string(got), want) {
			t.Errorf("build.go lacks %q:\n%s", want, got)
		}
	}
}
