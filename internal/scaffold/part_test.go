package scaffold

import (
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// editFile writes src, runs edits on it and returns the saved result.
func editFile(t *testing.T, src string, edits func(*goEdit) error) (string, error) {
	t.Helper()
	p := filepath.Join(t.TempDir(), "x.go")
	err := os.WriteFile(p, []byte(src), 0o600)
	if err != nil {
		t.Fatal(err)
	}
	e, err := loadGo(p)
	if err != nil {
		t.Fatal(err)
	}
	err = edits(e)
	if err != nil {
		return "", err
	}
	err = e.save()
	if err != nil {
		t.Fatal(err)
	}
	return read(t, p), nil
}

func read(t *testing.T, p string) string {
	t.Helper()
	b, err := os.ReadFile(p) //nolint:gosec // the test's own file
	if err != nil {
		t.Fatal(err)
	}
	return string(b)
}

func wantIn(t *testing.T, got string, wants ...string) {
	t.Helper()
	for _, w := range wants {
		if !strings.Contains(got, w) {
			t.Errorf("lacks %q:\n%s", w, got)
		}
	}
}

// Payssage's and Univents' Build takes the config and returns the
// BuildFunc: the edits go into the literal, with its Deps' name.
func TestBuildEditsInAClosure(t *testing.T) {
	got, err := editFile(t, `package app

import (
	"github.com/TrieOH/ts/kit/backend"
	"github.com/TrieOH/ts/kit/httpserver"
)

func Build(cfg config.Config) backend.BuildFunc {
	return func(ctx context.Context, deps *backend.Deps, r chi.Router) error {
		api := server.New(
			todos.New(todos.Deps{}),
		)
		chains, err := deps.Chains(httpserver.Primitives{})
		_ = chains
		return err
	}
}
`, func(e *goEdit) error {
		err := e.startJobs()
		if err != nil {
			return err
		}
		return e.authChains()
	})
	if err != nil {
		t.Fatal(err)
	}
	wantIn(t, got,
		"\t\t)\n\t\terr := deps.Jobs.Start(api)\n\t\tif err != nil {\n\t\t\treturn err\n\t\t}\n\t\tchains, err := deps.Chains(deps.IDX.Auth)")
	if strings.Contains(got, "kit/httpserver") {
		t.Errorf("the unused httpserver import stayed:\n%s", got)
	}
}

// A part's field goes after the parts' fields, not among the Backend's
// own, and never between a field and its comment.
func TestConfigFieldPlace(t *testing.T) {
	got, err := editFile(t, `package config

type Config struct {
	libconfig.Server

	Postgres libconfig.Postgres

	// Jobs runs the background work.
	Jobs libconfig.Jobs

	// Feature fields
	AppURL string
}
`, func(e *goEdit) error { return e.configField("SMTP", "SMTP libconfig.SMTP") })
	if err != nil {
		t.Fatal(err)
	}
	wantIn(t, got, "\tPostgres libconfig.Postgres\n\tSMTP     libconfig.SMTP\n\n\t// Jobs runs the background work.\n")
}

func TestModulesFieldCreated(t *testing.T) {
	got, err := editFile(t, `package main

func main() {
	backend.Run(backend.App{
		Name:  "x",
		Build: app.Build,
	})
}
`, func(e *goEdit) error { return e.module("email", "email.Module(cfg.SMTP)") })
	if err != nil {
		t.Fatal(err)
	}
	wantIn(t, got, "\t\tModules: []backend.Module{\n\t\t\temail.Module(cfg.SMTP),\n\t\t},\n\t\tBuild: app.Build,")
}

func TestOneLineAppIsByHand(t *testing.T) {
	_, err := editFile(t, `package main

func main() { backend.Run(backend.App{Build: app.Build}) }
`, func(e *goEdit) error { return e.module("email", "email.Module(cfg.SMTP)") })
	hand, ok := errors.AsType[*byHandError](err)
	if !ok || !strings.Contains(hand.what, "email.Module(cfg.SMTP)") {
		t.Fatalf("got %v, want the line to paste", err)
	}
}

// Fields after IdentityX go in the next group, as ts new backend writes
// them.
func TestConfigFieldAfterIdentityX(t *testing.T) {
	for _, tc := range []struct{ src, want string }{
		{"\tIdentityX identityx.Config\n\n\tSMTP libconfig.SMTP\n", "\tIdentityX identityx.Config\n\n\tPostgres libconfig.Postgres\n\tSMTP     libconfig.SMTP\n"},
		{"\tIdentityX identityx.Config\n", "\tIdentityX identityx.Config\n\n\tPostgres libconfig.Postgres\n}"},
	} {
		got, err := editFile(t, "package config\n\ntype Config struct {\n\tlibconfig.Server\n\n"+tc.src+"}\n",
			func(e *goEdit) error { return e.configField("Postgres", "Postgres libconfig.Postgres") })
		if err != nil {
			t.Fatal(err)
		}
		wantIn(t, got, tc.want)
	}
}

// Parts added one by one make the same app.go as a Backend made with them.
func TestPartsAddedToApp(t *testing.T) {
	root := newTestBackend(t) // with db and problems
	for _, part := range []string{"auth", "email", "jobs"} {
		res, err := AddPart(root, part)
		if err != nil {
			t.Fatalf("%s: %v", part, err)
		}
		if len(res.ByHand) != 0 {
			t.Errorf("%s leaves by hand: %v", part, res.ByHand)
		}
		_, err = AddPart(root, part)
		if err == nil {
			t.Errorf("%s was added twice", part)
		}
	}
	all, err := renderFile("templates/backend/core/internal/app/app.go.tmpl", backendData{
		Name: "wspr", Title: "Wspr", Module: "wspr", DB: true, Problems: true, Auth: true, Email: true, Jobs: true,
	})
	if err != nil {
		t.Fatal(err)
	}
	if got := read(t, filepath.Join(root, "internal", "app", "app.go")); got != string(all) {
		t.Errorf("app.go is\n%s\nwant\n%s", got, all)
	}
}
