package scaffold

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/TrieOH/ts/internal/layout"
)

func TestAddJob(t *testing.T) {
	root := wireRoot(t, "package app\n")
	put := func(rel, body string) { writeSource(t, filepath.Join(root, rel), body) }
	put("go.mod", "module Svc\n")
	put(layout.FeaturesDir+"/webhooks/operations.go", "package webhooks\n\ntype Operations struct{}\n")

	for _, j := range []Job{
		{Feature: "webhooks", Name: "webhook.deliver", With: "delivery_id:uuid", GiveUp: "fail"},
		{Feature: "webhooks", Name: "redrive", Every: "6h"},
		{Feature: "webhooks", Name: "forget_old", Every: "24h"},
		{Feature: "webhooks", Name: "tell", With: "notice:*Notice"},
	} {
		_, err := AddJob(root, j)
		if err != nil {
			t.Fatalf("%s: %v", j.Name, err)
		}
	}
	got := read(t, filepath.Join(root, layout.FeaturesDir, "webhooks", "jobs.go"))
	for _, want := range []string{
		"\treturn jobs.List{\n\t\tjobs.On(\"webhook.deliver\", o.Deliver, jobs.GiveUp(o.Fail)),\n\t\tjobs.Every(6*time.Hour, \"webhooks.redrive\", o.Redrive),\n\t\tjobs.Daily(\"webhooks.forget_old\", o.ForgetOld),\n\t\tjobs.On(\"webhooks.tell\", o.Tell),\n\t}\n",
		"func (o *Operations) Deliver(ctx context.Context, deliveryID uuid.UUID) error {",
		"func (o *Operations) Fail(ctx context.Context, deliveryID uuid.UUID) error {",
		"func (o *Operations) Redrive(ctx context.Context) error {",
		"func (o *Operations) Tell(ctx context.Context, notice *models.Notice) error {",
		"import (\n\t\"Svc/models\"\n\t\"context\"\n\t\"errors\"\n\t\"time\"\n\t\"uuid\"\n\n\t\"github.com/TrieOH/ts/kit/jobs\"\n)",
	} {
		if !strings.Contains(got, want) {
			t.Errorf("jobs.go lacks %q:\n%s", want, got)
		}
	}

	for want, j := range map[string]Job{
		"already":                 {Feature: "webhooks", Name: "redrive", Every: "6h"},
		"say what it's queued":    {Feature: "webhooks", Name: "other"},
		"whole hours":             {Feature: "webhooks", Name: "other", Every: "90m"},
		"the next run is its":     {Feature: "webhooks", Name: "other", Every: "6h", GiveUp: "fail"},
		"or a type of models":     {Feature: "webhooks", Name: "other", With: "x:float"},
		"isn't a feature here":    {Feature: "nope", Name: "other", Every: "6h"},
		"lowercase words joined ": {Feature: "webhooks", Name: "Other", Every: "6h"},
	} {
		_, err := AddJob(root, j)
		if err == nil || !strings.Contains(err.Error(), want) {
			t.Errorf("%+v: err = %v, want %q", j, err, want)
		}
	}
}

func writeSource(t *testing.T, path, body string) {
	t.Helper()
	err := os.MkdirAll(filepath.Dir(path), 0o750)
	if err != nil {
		t.Fatal(err)
	}
	err = os.WriteFile(path, []byte(body), 0o600)
	if err != nil {
		t.Fatal(err)
	}
}
