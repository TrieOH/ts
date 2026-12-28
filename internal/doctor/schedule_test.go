package doctor

import (
	"os"
	"path/filepath"
	"testing"

	"github.com/TrieOH/ts/internal/layout"
)

// A job runs in production only when a cron of the Worker has its interval.
func TestScheduleNeedsAClock(t *testing.T) {
	root := t.TempDir()
	for name, src := range map[string]string{
		layout.FeaturesDir + "/a/jobs.go": `package a

import "github.com/TrieOH/ts/kit/jobs"

func (o *Operations) Jobs() jobs.List {
	return jobs.List{
		jobs.Daily("a.daily", o.A),
		jobs.Every(6*time.Hour, "a.often", o.A),
		jobs.Every(time.Hour, "a.lost", o.A),
	}
}
`,
		layout.CloudflareDir + "/src/index.ts": `const OFTEN = "0 */6 * * *";
const SCHEDULE: Record<string, string> = { [OFTEN]: "6h", "0 3 * * *": "24h" };
`,
	} {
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
	d := &doctor{root: root}
	err := d.schedule()
	if err != nil {
		t.Fatal(err)
	}
	if len(d.found) != 1 || d.found[0].Check != NoClock || d.found[0].What != "a.lost runs every 1h, and the Worker has no cron for that" {
		t.Errorf("found %+v, want only the hourly job", d.found)
	}
}
