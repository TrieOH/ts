package scaffold

import (
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/TrieOH/ts/internal/layout"
)

const serverGen = `package server

import (
	"Svc/internal/features/alpha"
	"Svc/internal/features/beta"
	gam "Svc/internal/features/gamma"
)

func New(
	alphaOps *alpha.Operations,
	betaOps *beta.Operations,
	gammaOps *gam.Operations,
) *Server {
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
	put(layout.ServerGoFile, serverGen)
	put(filepath.Join(layout.AppDir, "build.go"), build)
	put(filepath.Join(layout.FeaturesDir, "beta", "operations.go"), "package beta\n\ntype Deps struct {\n\tDB *db.DB\n}\n")
	return root
}

func TestWireInsertsInFolderOrder(t *testing.T) {
	root := wireRoot(t, `package app

import (
	"Svc/internal/features/alpha"
	gam "Svc/internal/features/gamma"
	"Svc/gen/db"
)

func Build() {
	db := db.NewDB(nil)
	srv := server.New(
		alpha.New(alpha.Deps{}),
		gam.New(gam.Deps{}),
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
		"\t\talpha.New(alpha.Deps{}),\n\t\tbeta.New(beta.Deps{DB: db}),\n\t\tgam.New(",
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

func Build() { _ = server.New(alpha.New(nil), gam.New(nil)) }
`)
	_, err := Wire(root)
	if !errors.Is(err, ErrWireByHand) || !strings.Contains(err.Error(), "beta.New(beta.Deps{DB: queries})") {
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
		t.Errorf("wrote %v, want spec, operations and model (the test comes with db)", files)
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
	if !strings.Contains(string(spec), "    ApiKey: { x-go-type: models.ApiKey }\n") {
		t.Errorf("spec.yml:\n%s", spec)
	}
	_, err = AddFeature(root, "api_keys")
	if err == nil {
		t.Error("the same feature was written twice")
	}
}

// A new Backend's Build calls server.New() and has no db: the first feature
// with one opens the call and brings it along.
func TestWireOpensAnEmptyCallAndAddsDB(t *testing.T) {
	root := wireRoot(t, `package app

import "Svc/gen/openapi"

func Build(d *backend.Deps) {
	srv := server.New()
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
		"\tqueries := db.NewDB(d.DB)\n\tsrv := server.New(\n\t\talpha.New(alpha.Deps{}),\n\t\tbeta.New(beta.Deps{DB: queries}),\n\t\tgam.New(gam.Deps{}),\n\t)\n\topenapi.Mount(srv)",
		"\t\"Svc/gen/db\"\n",
	} {
		if !strings.Contains(string(got), want) {
			t.Errorf("build.go lacks %q:\n%s", want, got)
		}
	}
}

// Build makes a feature that others need before the call, and passes the
// variable.
func TestWireKnowsAFeatureByItsVariable(t *testing.T) {
	build := `package app

func Build() {
	queries := db.NewDB(nil)
	first := alpha.New(alpha.Deps{})
	srv := server.New(
		first,
		%s,
	)
	_ = srv
}
`
	root := wireRoot(t, fmt.Sprintf(build, "gam.New(gam.Deps{Alpha: first})"))
	wired, err := Wire(root)
	if err != nil || len(wired) != 1 || wired[0] != "beta" {
		t.Fatalf("wired %v, %v, want [beta]", wired, err)
	}
	got, err := os.ReadFile(filepath.Join(root, layout.AppDir, "build.go")) //nolint:gosec // the test's own file
	if err != nil {
		t.Fatal(err)
	}
	if want := "\t\tfirst,\n\t\tbeta.New(beta.Deps{DB: queries}),\n\t\tgam.New("; !strings.Contains(string(got), want) {
		t.Errorf("build.go lacks %q:\n%s", want, got)
	}

	_, err = Wire(wireRoot(t, fmt.Sprintf(build, "d.gamma")))
	if !errors.Is(err, ErrWireByHand) || !strings.Contains(err.Error(), "build.go:8") {
		t.Errorf("an argument ts can't read: got %v, want it named", err)
	}
}

// A Backend that keeps its features in a struct gets a field, the line that
// builds it and the argument.
func TestWireAddsAFieldWhenFeaturesAreFields(t *testing.T) {
	root := wireRoot(t, `package app

import (
	"Svc/internal/features/alpha"
	gam "Svc/internal/features/gamma"
)

type features struct {
	db *db.DB

	alpha *alpha.Operations
	gamma *gam.Operations
}

func newFeatures(p *parts) *features {
	f := &features{}
	f.gamma = gam.New(gam.Deps{})
	f.alpha = alpha.New(alpha.Deps{DB: p.db, Gamma: f.gamma})
	return f
}

func (f *features) server() *server.Server {
	return server.New(
		f.alpha,
		f.gamma,
	)
}
`)
	wired, err := Wire(root)
	if err != nil || len(wired) != 1 || wired[0] != "beta" {
		t.Fatalf("wired %v, %v", wired, err)
	}
	got, err := os.ReadFile(filepath.Join(root, layout.AppDir, "build.go")) //nolint:gosec // the test's own file
	if err != nil {
		t.Fatal(err)
	}
	for _, want := range []string{
		"	gamma *gam.Operations\n	beta  *beta.Operations\n}",
		"Gamma: f.gamma})\n	f.beta = beta.New(beta.Deps{DB: p.db})\n	return f",
		"		f.alpha,\n		f.beta,\n		f.gamma,\n",
		`"Svc/internal/features/beta"`,
	} {
		if !strings.Contains(string(got), want) {
			t.Errorf("no %q in:\n%s", want, got)
		}
	}
}
