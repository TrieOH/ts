package scaffold

import (
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strconv"
	"strings"

	"go.yaml.in/yaml/v3"
)

// ComposeFile is the app's local dev stack: each backend and, with the db
// part, its Postgres. `just up` and `just run <svc>` start it.
const ComposeFile = "compose.yml"

// composeHeader starts a compose.yml that has no service yet.
const composeHeader = `# The local dev stack: every backend, and the Postgres of each one with the
# db part. ts new backend and ts add db add to it. Start it with just up, or
# one backend (its database migrated first) with just run <svc>. Each
# service reads its backend's .env.
services: {}
`

var (
	composeDBPort  = regexp.MustCompile(`"(?:[\d.]+:)?(\d+):5432"`)
	composeAPIPort = regexp.MustCompile(`"(?:[\d.]+:)?(\d+):8080"`)
)

// AddToCompose adds the Backend at dir to the app's compose.yml (written
// when missing): a service built from its Dockerfile and, when db is on, its
// Postgres, <name>-db. It returns the file when it changed it.
func AddToCompose(appRoot, dir, name string, db bool) (string, error) {
	path := filepath.Join(appRoot, ComposeFile)
	src, err := readCompose(path)
	if err != nil {
		return "", err
	}
	if composeHas(src, name) {
		return "", nil
	}
	self, err := filepath.Rel(appRoot, dir)
	if err != nil {
		return "", err
	}
	self = filepath.ToSlash(self)
	network := sharedNetwork(src)
	var blocks []string
	if db {
		blocks = append(blocks, dbService(name, self, nextPort(src, composeDBPort, 5432), network))
	}
	blocks = append(blocks, apiService(name, self, nextPort(src, composeAPIPort, 8080), db, network))
	src, err = insertServices(src, blocks)
	if err != nil {
		return "", err
	}
	if db {
		src = addVolume(src, name+"_db_data")
	}
	return path, os.WriteFile(path, []byte(src), 0o644) //nolint:gosec // source, readable like the rest of the tree
}

// AddDBToCompose gives an existing Backend's compose service its Postgres
// (ts add db). It returns the file when it changed it, and "" when the app
// has no compose.yml or the Backend isn't in it (then there's nothing to
// add to).
func AddDBToCompose(appRoot, dir, name string) (string, error) {
	path := filepath.Join(appRoot, ComposeFile)
	raw, err := os.ReadFile(path) //nolint:gosec // the app's own compose.yml
	if errors.Is(err, fs.ErrNotExist) {
		return "", nil
	}
	if err != nil {
		return "", err
	}
	src := string(raw)
	if !composeHas(src, name) || composeHas(src, name+"-db") {
		return "", nil
	}
	self, err := filepath.Rel(appRoot, dir)
	if err != nil {
		return "", err
	}
	lines := strings.Split(src, "\n")
	at := slices.Index(lines, "  "+name+":")
	end := at + 1
	for end < len(lines) && (strings.HasPrefix(lines[end], "    ") || strings.TrimSpace(lines[end]) == "") {
		end++
	}
	for end > at+1 && strings.TrimSpace(lines[end-1]) == "" {
		end--
	}
	dependsOn := []string{"    depends_on:", "      " + name + "-db:", "        condition: service_healthy"}
	lines = slices.Insert(lines, end, dependsOn...)
	src = strings.Join(lines, "\n")
	network := sharedNetwork(src)
	src, err = insertServices(src, []string{dbService(name, filepath.ToSlash(self), nextPort(src, composeDBPort, 5432), network)})
	if err != nil {
		return "", err
	}
	src = addVolume(src, name+"_db_data")
	return path, os.WriteFile(path, []byte(src), 0o644) //nolint:gosec // source, readable like the rest of the tree
}

func readCompose(path string) (string, error) {
	raw, err := os.ReadFile(path) //nolint:gosec // the app's own compose.yml
	if errors.Is(err, fs.ErrNotExist) {
		return composeHeader, nil
	}
	return string(raw), err
}

func composeHas(src, service string) bool {
	return slices.Contains(strings.Split(src, "\n"), "  "+service+":")
}

// nextPort is the first host port from start that src doesn't map yet.
func nextPort(src string, re *regexp.Regexp, start int) int {
	used := map[int]bool{}
	for _, m := range re.FindAllStringSubmatch(src, -1) {
		n, _ := strconv.Atoi(m[1])
		used[n] = true
	}
	for used[start] {
		start++
	}
	return start
}

// sharedNetwork returns the single non-external network every existing backend
// service (those with a build section) lists in src, or "" if there are none,
// any backend lists none or multiple, or they differ. Networks marked external
// in the top-level networks: map are ignored.
func sharedNetwork(src string) string {
	var doc struct {
		Services map[string]struct {
			Build    any       `yaml:"build"`
			Networks yaml.Node `yaml:"networks"`
		} `yaml:"services"`
		Networks map[string]struct {
			External yaml.Node `yaml:"external"`
		} `yaml:"networks"`
	}
	err := yaml.Unmarshal([]byte(src), &doc)
	if err != nil {
		return ""
	}
	external := map[string]bool{}
	for name, net := range doc.Networks {
		if isExternalNetwork(net.External) {
			external[name] = true
		}
	}
	var shared string
	for _, svc := range doc.Services {
		if svc.Build == nil {
			continue
		}
		var nets []string
		for _, n := range serviceNetworks(svc.Networks) {
			if !external[n] {
				nets = append(nets, n)
			}
		}
		if len(nets) != 1 {
			return ""
		}
		if shared == "" {
			shared = nets[0]
		} else if shared != nets[0] {
			return ""
		}
	}
	return shared
}

func isExternalNetwork(n yaml.Node) bool {
	switch n.Kind {
	case yaml.ScalarNode:
		var b bool
		err := n.Decode(&b)
		return err == nil && b
	case yaml.MappingNode:
		return true
	default:
		return false
	}
}

func serviceNetworks(n yaml.Node) []string {
	switch n.Kind {
	case yaml.SequenceNode:
		out := make([]string, 0, len(n.Content))
		for _, item := range n.Content {
			if item.Value != "" {
				out = append(out, item.Value)
			}
		}
		return out
	case yaml.MappingNode:
		out := make([]string, 0, len(n.Content)/2)
		for i := 0; i+1 < len(n.Content); i += 2 {
			if n.Content[i].Value != "" {
				out = append(out, n.Content[i].Value)
			}
		}
		return out
	default:
		return nil
	}
}

// dbService is <name>-db. The Postgres image takes the database and role
// from POSTGRES_*, which the backend's .env names <PREFIX>_POSTGRES_*: the
// entrypoint maps them, so the credentials are set once.
func dbService(name, self string, port int, network string) string {
	p := strings.ToUpper(name) + "_POSTGRES_"
	s := fmt.Sprintf(`  %[1]s-db:
    image: postgres:19
    env_file:
      - path: %[2]s/.env
        required: false # until it's copied from .example.env
    entrypoint:
      - /bin/sh
      - -c
      - POSTGRES_DB="$$%[3]sDB" POSTGRES_USER="$$%[3]sUSER" POSTGRES_PASSWORD="$$%[3]sPASSWORD" exec docker-entrypoint.sh postgres
    ports:
      - "127.0.0.1:%[4]d:5432"
    volumes:
      - %[1]s_db_data:/var/lib/postgresql
    healthcheck:
      test: ["CMD-SHELL", "pg_isready -U \"$${%[3]sUSER}\" -d \"$${%[3]sDB}\""]
      interval: 5s
      timeout: 5s
      retries: 10
`, name, self, p, port)
	if network != "" {
		s += "    networks:\n      - " + network + "\n"
	}
	return s
}

// apiService is the Backend itself, built like it deploys.
func apiService(name, self string, port int, db bool, network string) string {
	s := fmt.Sprintf(`  %[1]s:
    build:
      context: .
      dockerfile: %[2]s/Dockerfile
      args:
        GO_VERSION: ${GO_VERSION:-} # from tools.versions, loaded by just
    env_file:
      - path: %[2]s/.env
        required: false # until it's copied from .example.env
    ports:
      - "127.0.0.1:%[3]d:8080"
`, name, self, port)
	if db {
		s += "    depends_on:\n      " + name + "-db:\n        condition: service_healthy\n"
	}
	if network != "" {
		s += "    networks:\n      - " + network + "\n"
	}
	return s
}

// insertServices adds blocks at the end of the top-level services: map.
func insertServices(src string, blocks []string) (string, error) {
	lines := strings.Split(src, "\n")
	at := slices.IndexFunc(lines, func(l string) bool { return l == "services:" || l == "services: {}" })
	if at < 0 {
		return "", errors.New(ComposeFile + " has no top-level services: to add to")
	}
	lines[at] = "services:"
	end := at + 1
	for end < len(lines) && (lines[end] == "" || strings.HasPrefix(lines[end], " ") || strings.HasPrefix(lines[end], "#")) {
		end++
	}
	for end > at+1 && strings.TrimSpace(lines[end-1]) == "" {
		end--
	}
	var add []string
	for _, b := range blocks {
		if end > at+1 || len(add) > 0 {
			add = append(add, "")
		}
		add = append(add, strings.Split(strings.TrimRight(b, "\n"), "\n")...)
	}
	lines = slices.Insert(lines, end, add...)
	return strings.Join(lines, "\n"), nil
}

// addVolume declares a named volume at the end of the top-level volumes:
// map, which it adds when missing.
func addVolume(src, volume string) string {
	lines := strings.Split(strings.TrimRight(src, "\n"), "\n")
	at := slices.Index(lines, "volumes:")
	if at < 0 {
		return strings.Join(lines, "\n") + "\n\nvolumes:\n  " + volume + ":\n"
	}
	end := at + 1
	for end < len(lines) && strings.HasPrefix(lines[end], "  ") {
		end++
	}
	lines = slices.Insert(lines, end, "  "+volume+":")
	return strings.Join(lines, "\n") + "\n"
}
