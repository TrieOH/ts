package jobgen

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/TrieOH/ts/internal/layout"
)

const webhooks = `package webhooks

import (
	"context"
	"time"
	"uuid"

	"shop/models"

	"github.com/TrieOH/ts/kit/jobs"
)

const often = 6 * time.Hour

func (o *Operations) Jobs() jobs.List {
	return append(jobs.List{
		jobs.On("webhook.deliver", o.Deliver, jobs.GiveUp(o.Fail)),
		jobs.On("webhook.tell", o.Tell),
		jobs.Every(often, "webhook.redrive", o.Redrive),
		jobs.Daily("cleanup_webhooks", func(ctx context.Context) error { return o.DB.Clean(ctx) }),
	}, o.Audit.Jobs()...)
}

func (o *Operations) Deliver(ctx context.Context, deliveryID uuid.UUID) error { return nil }
func (o *Operations) Fail(ctx context.Context, deliveryID uuid.UUID) error    { return nil }
func (o *Operations) Tell(ctx context.Context, _ *models.Notice) error        { return nil }
func (o *Operations) Redrive(ctx context.Context) error                       { return nil }
`

const erase = `package erase

import "github.com/TrieOH/ts/kit/jobs"

func (e *Eraser) Jobs() jobs.List { return jobs.List{jobs.Daily("erase_deleted", e.Run)} }
`

func backend(t *testing.T, files map[string]string) string {
	t.Helper()
	root := t.TempDir()
	for name, src := range files {
		path := filepath.Join(root, name)
		err := os.MkdirAll(filepath.Dir(path), 0o750)
		if err != nil {
			t.Fatal(err)
		}
		err = os.WriteFile(path, []byte(src), 0o600)
		if err != nil {
			t.Fatal(err)
		}
	}
	return root
}

func TestReadAndWrite(t *testing.T) {
	root := backend(t, map[string]string{
		layout.FeaturesDir + "/webhooks/operations.go": webhooks,
		layout.FeaturesDir + "/webhooks/spec.yml":      "paths: {}\n",
		layout.JobsDir + "/erase/erase.go":             erase,
	})
	found, err := Read(root)
	if err != nil {
		t.Fatal(err)
	}
	got := make([]string, 0, len(found))
	for _, j := range found {
		got = append(got, j.Name+" "+j.When()+" "+j.Owner)
	}
	want := "cleanup_webhooks daily webhooks|erase_deleted daily erase|webhook.deliver when queued webhooks|webhook.redrive every 6h webhooks|webhook.tell when queued webhooks"
	if strings.Join(got, "|") != want {
		t.Errorf("read %v, want %s", got, want)
	}
	if found[3].Every != 6*time.Hour {
		t.Errorf("webhook.redrive runs every %s", found[3].Every)
	}

	err = Run(root)
	if err != nil {
		t.Fatal(err)
	}
	src, err := os.ReadFile(filepath.Join(root, layout.QueueDir, "jobs.gen.go")) //nolint:gosec // the test's own file
	if err != nil {
		t.Fatal(err)
	}
	for _, want := range []string{
		"func (q *Queue) WebhookDeliver(ctx context.Context, deliveryID uuid.UUID, opts ...kit.SendOption) error {\n\treturn kit.Send(ctx, q.to, \"webhook.deliver\", deliveryID, opts...)",
		"func (q *Queue) WebhookTell(ctx context.Context, arg *models.Notice, opts ...kit.SendOption) error {",
		"func (q *Queue) CleanupWebhooks(ctx context.Context, opts ...kit.SendOption) error {\n\treturn kit.Send(ctx, q.to, \"cleanup_webhooks\", nil, opts...)",
		`"shop/models"`, `"uuid"`, `kit "github.com/TrieOH/ts/kit/jobs"`,
	} {
		if !strings.Contains(string(src), want) {
			t.Errorf("gen/jobs lacks %q:\n%s", want, src)
		}
	}
}

func TestReadSaysWhatIsWrong(t *testing.T) {
	list := func(entry, more string) map[string]string {
		return map[string]string{layout.FeaturesDir + "/a/jobs.go": "package a\n\nimport \"github.com/TrieOH/ts/kit/jobs\"\n\nfunc (o *Operations) Jobs() jobs.List { return jobs.List{" + entry + "} }\n" + more}
	}
	for want, files := range map[string]map[string]string{
		"move it to models":            list(`jobs.On("a.go", o.Go)`, "func (o *Operations) Go(ctx context.Context, a Args) error { return nil }\n"),
		"an id, or a type of models":   list(`jobs.On("a.go", o.Go)`, "func (o *Operations) Go(ctx context.Context) error { return nil }\n"),
		"can't see what it takes":      list(`jobs.On("a.go", o.Other.Go)`, ""),
		"write the job's name out":     list(`jobs.Daily(name(), o.Go)`, ""),
		"words of lowercase letters":   list(`jobs.Daily("A Job", o.Go)`, ""),
		"write how often it runs out":  list(`jobs.Every(o.often, "a.go", o.Go)`, ""),
		"also declares a job called a": list(`jobs.Daily("a.go", o.Go), jobs.Daily("a.go", o.Go)`, ""),
	} {
		_, err := Read(backend(t, files))
		if err == nil || !strings.Contains(err.Error(), want) {
			t.Errorf("err = %v, want %q", err, want)
		}
	}
}

func TestNoJobsNoPackage(t *testing.T) {
	root := backend(t, map[string]string{layout.QueueDir + "/jobs.gen.go": "package jobs\n"})
	err := Run(root)
	if err != nil {
		t.Fatal(err)
	}
	_, err = os.Stat(filepath.Join(root, layout.QueueDir))
	if err == nil {
		t.Error("gen/jobs stays without a job")
	}
}
