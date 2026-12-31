package scaffold

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	"go.yaml.in/yaml/v3"
)

func TestAddToComposeAndDB(t *testing.T) {
	app := t.TempDir()
	write := func(rel, s string) {
		t.Helper()
		err := os.WriteFile(filepath.Join(app, rel), []byte(s), 0o600)
		if err != nil {
			t.Fatal(err)
		}
	}
	write(ComposeFile, composeHeader)
	for _, c := range []struct {
		name string
		db   bool
	}{{"todo", true}, {"billing", false}, {"orders", true}} {
		_, err := AddToCompose(app, filepath.Join(app, "api", c.name), c.name, c.db)
		if err != nil {
			t.Fatal(err)
		}
	}
	_, err := AddDBToCompose(app, filepath.Join(app, "api", "billing"), "billing")
	if err != nil {
		t.Fatal(err)
	}
	raw, err := os.ReadFile(filepath.Join(app, ComposeFile)) //nolint:gosec // test file
	if err != nil {
		t.Fatal(err)
	}
	var doc struct {
		Services map[string]struct {
			Ports   []string `yaml:"ports"`
			EnvFile []struct {
				Path string `yaml:"path"`
			} `yaml:"env_file"`
			DependsOn map[string]any `yaml:"depends_on"`
		} `yaml:"services"`
		Volumes map[string]any `yaml:"volumes"`
	}
	err = yaml.Unmarshal(raw, &doc)
	if err != nil {
		t.Fatalf("compose.yml doesn't parse: %v\n%s", err, raw)
	}
	want := map[string]string{
		"todo-db": "127.0.0.1:5432:5432", "todo": "127.0.0.1:8080:8080",
		"billing": "127.0.0.1:8081:8080", "orders-db": "127.0.0.1:5433:5432",
		"orders": "127.0.0.1:8082:8080", "billing-db": "127.0.0.1:5434:5432",
	}
	for svc, port := range want {
		s, ok := doc.Services[svc]
		if !ok || len(s.Ports) != 1 || s.Ports[0] != port {
			t.Errorf("%s: %+v, want port %s\n%s", svc, s, port, raw)
		}
	}
	for _, svc := range []string{"todo", "orders", "billing"} {
		_, ok := doc.Services[svc].DependsOn[svc+"-db"]
		if !ok {
			t.Errorf("%s doesn't depend on %s-db:\n%s", svc, svc, raw)
		}
		if doc.Services[svc].EnvFile[0].Path != "api/"+svc+"/.env" {
			t.Errorf("%s env_file = %v", svc, doc.Services[svc].EnvFile)
		}
	}
	for _, v := range []string{"todo_db_data", "orders_db_data", "billing_db_data"} {
		_, ok := doc.Volumes[v]
		if !ok {
			t.Errorf("no volume %s:\n%s", v, raw)
		}
	}
	if !strings.Contains(string(raw), `POSTGRES_PASSWORD="$$TODO_POSTGRES_PASSWORD"`) {
		t.Errorf("todo-db doesn't map the backend's prefixed credentials:\n%s", raw)
	}
	again, err := AddToCompose(app, filepath.Join(app, "api", "todo"), "todo", true)
	if err != nil || again != "" {
		t.Errorf("adding todo again: %q, %v; want nothing to do", again, err)
	}
}

func TestNextPortMatchesBothFormats(t *testing.T) {
	app := t.TempDir()
	existing := `services:
  a-db:
    ports:
      - "5432:5432"
  b-db:
    ports:
      - "5433:5432"
  c-db:
    ports:
      - "127.0.0.1:5434:5432"
  d-db:
    ports:
      - "127.0.0.1:5435:5432"
  a:
    ports:
      - "8080:8080"
  b:
    ports:
      - "8081:8080"
  c:
    ports:
      - "127.0.0.1:8082:8080"
  d:
    ports:
      - "127.0.0.1:8083:8080"
`
	err := os.WriteFile(filepath.Join(app, ComposeFile), []byte(existing), 0o600)
	if err != nil {
		t.Fatal(err)
	}
	_, err = AddToCompose(app, filepath.Join(app, "api", "wspr"), "wspr", true)
	if err != nil {
		t.Fatal(err)
	}
	raw, err := os.ReadFile(filepath.Join(app, ComposeFile)) //nolint:gosec // test file
	if err != nil {
		t.Fatal(err)
	}
	var doc struct {
		Services map[string]struct {
			Ports []string `yaml:"ports"`
		} `yaml:"services"`
	}
	err = yaml.Unmarshal(raw, &doc)
	if err != nil {
		t.Fatalf("compose.yml doesn't parse: %v\n%s", err, raw)
	}
	if got := doc.Services["wspr-db"].Ports; len(got) != 1 || got[0] != "127.0.0.1:5436:5432" {
		t.Errorf("wspr-db ports = %v, want [127.0.0.1:5436:5432]", got)
	}
	if got := doc.Services["wspr"].Ports; len(got) != 1 || got[0] != "127.0.0.1:8084:8080" {
		t.Errorf("wspr ports = %v, want [127.0.0.1:8084:8080]", got)
	}
}

func TestComposeJoinsSharedNetwork(t *testing.T) {
	cases := []struct {
		name    string
		compose string
		wantNet string
	}{
		{
			name: "shared single network",
			compose: `services:
  alpha:
    build:
      context: .
    networks:
      - internal
  beta:
    build:
      context: .
    networks:
      - internal
  mailpit:
    image: axllent/mailpit
`,
			wantNet: "internal",
		},
		{
			name: "no network",
			compose: `services:
  alpha:
    build:
      context: .
`,
			wantNet: "",
		},
		{
			name: "differing networks",
			compose: `services:
  alpha:
    build:
      context: .
    networks:
      - internal
  beta:
    build:
      context: .
    networks:
      - other
`,
			wantNet: "",
		},
		{
			name: "shared internal plus external network",
			compose: `services:
  alpha:
    build:
      context: .
    networks:
      - internal
      - obs-net
  beta:
    build:
      context: .
    networks:
      - internal
      - obs-net
networks:
  internal:
    external: false
  obs-net:
    external: true
`,
			wantNet: "internal",
		},
		{
			name: "only external network",
			compose: `services:
  alpha:
    build:
      context: .
    networks:
      - obs-net
networks:
  obs-net:
    external: true
`,
			wantNet: "",
		},
		{
			name: "two non-external networks",
			compose: `services:
  alpha:
    build:
      context: .
    networks:
      - internal
      - backend
networks:
  internal:
    driver: bridge
  backend:
    external: false
`,
			wantNet: "",
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			app := t.TempDir()
			err := os.WriteFile(filepath.Join(app, ComposeFile), []byte(tc.compose), 0o600)
			if err != nil {
				t.Fatal(err)
			}
			// ts new backend (with db) and a second backend without db followed by ts add db.
			_, err = AddToCompose(app, filepath.Join(app, "api", "wspr"), "wspr", true)
			if err != nil {
				t.Fatal(err)
			}
			_, err = AddToCompose(app, filepath.Join(app, "api", "billing"), "billing", false)
			if err != nil {
				t.Fatal(err)
			}
			_, err = AddDBToCompose(app, filepath.Join(app, "api", "billing"), "billing")
			if err != nil {
				t.Fatal(err)
			}
			raw, err := os.ReadFile(filepath.Join(app, ComposeFile)) //nolint:gosec // test file
			if err != nil {
				t.Fatal(err)
			}
			var doc struct {
				Services map[string]struct {
					Networks []string `yaml:"networks"`
				} `yaml:"services"`
			}
			err = yaml.Unmarshal(raw, &doc)
			if err != nil {
				t.Fatalf("compose.yml doesn't parse: %v\n%s", err, raw)
			}
			for _, svc := range []string{"wspr", "wspr-db", "billing", "billing-db"} {
				got := doc.Services[svc].Networks
				if tc.wantNet == "" {
					if len(got) != 0 {
						t.Errorf("%s networks = %v, want none\n%s", svc, got, raw)
					}
				} else if len(got) != 1 || got[0] != tc.wantNet {
					t.Errorf("%s networks = %v, want [%s]\n%s", svc, got, tc.wantNet, raw)
				}
			}
		})
	}
}
