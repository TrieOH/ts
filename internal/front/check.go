package front

import (
	"fmt"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strings"

	"github.com/TrieOH/ts/internal/doctor"
	"github.com/TrieOH/ts/internal/frontgen"
	"github.com/TrieOH/ts/internal/layout"
	"github.com/TrieOH/ts/internal/status"
)

// What doctor finds in a front end.
const (
	// DeadExport is something written by hand that nothing uses.
	DeadExport = "DEAD_EXPORT"
	// DeadLib is a library nothing imports.
	DeadLib = "DEAD_LIB"
)

// Status is what is left to do in the front end.
func (f Front) Status() status.Backend {
	b := status.Backend{Name: filepath.Base(f.Dir), Dir: f.Dir, Findings: []status.Finding{}}
	api, ok := f.Backend()
	if !ok || !f.Has("solid-js") {
		return b
	}
	add := func(check, what, fix string) {
		b.Findings = append(b.Findings, status.Finding{Check: check, What: what, Fix: fix})
	}
	_, err := os.Stat(filepath.Join(f.Dir, layout.GenDir, f.ShortName()))
	if err != nil {
		add("generated", "gen/"+f.ShortName()+" isn't there", "ts gen")
	}
	use, err := frontgen.UseOf(api, f.Dir)
	if err != nil {
		b.Skipped = append(b.Skipped, "the API: "+err.Error())
		return b
	}
	if len(use.MissingTexts) > 0 {
		add("texts", "errors with no text: "+strings.Join(use.MissingTexts, ", "), "write them in src/errors.ts")
	}
	if len(use.Unused) > 0 {
		add("routes", fmt.Sprintf("%d of the API's %d routes aren't used: %s", len(use.Unused), use.Routes, some(use.Unused, 5)), "")
	}
	return b
}

func some(names []string, n int) string {
	if len(names) <= n {
		return strings.Join(names, ", ")
	}
	return fmt.Sprintf("%s and %d more", strings.Join(names[:n], ", "), len(names)-n)
}

var (
	exported = regexp.MustCompile(`(?m)^export (?:async )?(?:const|function|class) ([A-Za-z_$][\w$]*)`)
	name     = regexp.MustCompile(`[A-Za-z_$][\w$]*`)
)

// Doctor is what the front end has and nothing uses.
func (f Front) Doctor() ([]doctor.Finding, error) {
	files, err := f.sources()
	if err != nil {
		return nil, err
	}
	count := map[string]int{}
	for _, src := range files {
		for _, n := range name.FindAllString(src.text, -1) {
			count[n]++
		}
	}
	var out []doctor.Finding
	for _, src := range files {
		// A route's exports are for the router, and a file at the top of src
		// is for the tools that start the app.
		if !strings.HasPrefix(src.path, "src/") || strings.Count(src.path, "/") == 1 || strings.HasPrefix(src.path, routesDir+"/") || strings.Contains(src.path, ".gen.") {
			continue
		}
		for _, m := range exported.FindAllStringSubmatchIndex(src.text, -1) {
			n := src.text[m[2]:m[3]]
			if count[n] > 1 {
				continue
			}
			out = append(out, doctor.Finding{
				Check: DeadExport, File: src.path, Line: strings.Count(src.text[:m[0]], "\n") + 1,
				What: n + " is exported and nothing uses it", Fix: "delete it",
			})
		}
	}
	return append(out, f.deadLibs(files)...), nil
}

// deadLibs are the dependencies no file names. One that another package here
// asks for beside itself is used by that one.
func (f Front) deadLibs(files []source) []doctor.Finding {
	peers := map[string]bool{}
	deps := sortedKeys(f.Dependencies)
	for _, dep := range slices.Concat(deps, sortedKeys(f.DevDependencies)) {
		p, err := readPackage(filepath.Join(f.Dir, "node_modules", filepath.FromSlash(dep)))
		if err != nil {
			return nil // nothing is installed, so there is no knowing
		}
		for peer := range p.Peers {
			peers[peer] = true
		}
	}
	var out []doctor.Finding
	for _, dep := range deps {
		used := peers[dep] || slices.ContainsFunc(files, func(src source) bool { return strings.Contains(src.text, dep) })
		if !used {
			out = append(out, doctor.Finding{Check: DeadLib, File: "package.json", Line: 1, What: dep + " is installed and nothing imports it", Fix: "remove it"})
		}
	}
	return out
}

func sortedKeys[V any](m map[string]V) []string {
	out := make([]string, 0, len(m))
	for k := range m {
		out = append(out, k)
	}
	slices.Sort(out)
	return out
}
