package front

import (
	"errors"
	"fmt"
	"os"
	"path"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
)

// routesDir is where the router finds the pages.
const routesDir = "src/routes"

// Page is a page to add.
type Page struct {
	// File is where it goes.
	File string
	// Outside is the address of a page it isn't drawn inside of, because that
	// one doesn't show what is under it. Whatever that page checks before it
	// opens isn't checked for this one.
	Outside string
	source  string
}

var segment = regexp.MustCompile(`^\$?[A-Za-z0-9][A-Za-z0-9_-]*$`)

// Address reads the address of a page, whose parameters can be $id, :id or
// {id}, and gives it with $id.
func Address(s string) (string, error) {
	var out []string
	for part := range strings.SplitSeq(strings.Trim(strings.TrimSpace(s), "/"), "/") {
		if part == "" {
			continue
		}
		if name, ok := strings.CutPrefix(part, ":"); ok {
			part = "$" + name
		} else if strings.HasPrefix(part, "{") && strings.HasSuffix(part, "}") {
			part = "$" + part[1:len(part)-1]
		}
		if !segment.MatchString(part) || strings.HasSuffix(part, "_") {
			return "", fmt.Errorf("%q can't be in an address: use letters, digits and -, and :name for a part that changes", part)
		}
		out = append(out, part)
	}
	return "/" + strings.Join(out, "/"), nil
}

// Title is the title a page gets when none is given: /my-events is My events.
func Title(address string) string {
	parts := strings.Split(address, "/")
	slices.Reverse(parts)
	for _, p := range parts {
		if p == "" || strings.HasPrefix(p, "$") {
			continue
		}
		p = strings.ReplaceAll(strings.ReplaceAll(p, "-", " "), "_", " ")
		return strings.ToUpper(p[:1]) + p[1:]
	}
	return "Home"
}

// router is the router's package.
func (f Front) router() (string, error) {
	for _, name := range []string{"@tanstack/solid-router", "@tanstack/react-router"} {
		if f.Has(name) {
			return name, nil
		}
	}
	return "", fmt.Errorf("%s doesn't use TanStack Router, so ts can't add a page to it", filepath.Base(f.Dir))
}

// route is a page or a layout that exists.
type route struct {
	file string // relative to routesDir
	// url is its address, and folder its path in routesDir, which has the
	// parts that aren't in the address. index is whether it is only a page,
	// never drawn around others.
	url, folder string
	index       bool
	// hides is whether it draws something and not what is under it.
	hides bool
}

var (
	routeID   = regexp.MustCompile(`createFileRoute\(\s*["']([^"']*)["']`)
	component = regexp.MustCompile(`\bcomponent\s*:`)
)

func (f Front) routes() ([]route, error) {
	files, err := f.sources()
	if err != nil {
		return nil, err
	}
	var out []route
	for _, src := range files {
		file, ok := strings.CutPrefix(src.path, routesDir+"/")
		if !ok {
			continue
		}
		m := routeID.FindStringSubmatch(src.text)
		if m == nil {
			continue
		}
		r := route{file: file, folder: strings.Trim(m[1], "/"), index: strings.HasSuffix(m[1], "/")}
		r.hides = component.MatchString(src.text) && !strings.Contains(src.text, "Outlet")
		var url []string
		for part := range strings.SplitSeq(r.folder, "/") {
			// _name draws around others and (name) only groups: neither is in
			// the address. name_ is, and isn't drawn inside of name.
			if part == "" || strings.HasPrefix(part, "_") || strings.HasPrefix(part, "(") {
				continue
			}
			url = append(url, strings.TrimSuffix(part, "_"))
		}
		r.url = "/" + strings.Join(url, "/")
		out = append(out, r)
	}
	return out, nil
}

// NewPage plans a blank page at address, as Address gives it. It fails when
// there is one already.
func (f Front) NewPage(address, title string) (Page, error) {
	router, err := f.router()
	if err != nil {
		return Page{}, err
	}
	routes, err := f.routes()
	if err != nil {
		return Page{}, err
	}
	for _, r := range routes {
		if r.url == address && (r.index || r.hides) {
			return Page{}, fmt.Errorf("%s is a page already: %s/%s", address, routesDir, r.file)
		}
	}
	page := Page{}
	parts := strings.Split(strings.Trim(address, "/"), "/")
	for i := range parts {
		if i == len(parts)-1 {
			break
		}
		above := "/" + strings.Join(strings.Split(strings.Trim(address, "/"), "/")[:i+1], "/")
		if slices.ContainsFunc(routes, func(r route) bool { return r.url == above && !r.index && r.hides }) {
			parts[i] += "_"
			page.Outside = above
		}
	}
	folder := strings.Join(parts, "/")
	id := path.Join("/", folder)
	if id != "/" {
		id += "/"
	}
	// Always an index: a page called events.tsx would be drawn around every
	// page under /events.
	page.File = filepath.Join(f.Dir, filepath.FromSlash(routesDir), filepath.FromSlash(folder), "index.tsx")
	page.source = fmt.Sprintf(`import { createFileRoute } from %q;

export const Route = createFileRoute(%s)({
  head: () => ({ meta: [{ title: %s }] }),
  component: Page,
});

function Page() {
  return (
    <main>
      <h1>{%s}</h1>
    </main>
  );
}
`, router, quote(id), quote(title), quote(title))
	return page, nil
}

// Write writes the page.
func (p Page) Write() error {
	err := os.MkdirAll(filepath.Dir(p.File), 0o750)
	if err != nil {
		return err
	}
	file, err := os.OpenFile(p.File, os.O_CREATE|os.O_EXCL|os.O_WRONLY, 0o644) //nolint:gosec // source, readable like the rest of the tree
	if err != nil {
		return err
	}
	_, err = file.WriteString(p.source)
	return errors.Join(err, file.Close())
}
