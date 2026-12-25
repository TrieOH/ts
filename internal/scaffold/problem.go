package scaffold

import (
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"regexp"
	"strconv"
	"strings"

	"github.com/TrieOH/ts/internal/layout"
	"github.com/TrieOH/ts/internal/problemgen"
)

// Problem is what `ts add problem` writes.
type Problem struct {
	Slug        string
	Status      int    // a new problem's HTTP status
	Title       string // default: the slug in title case
	Description string // default: the title as a sentence
	Error       string // the named error; default Err + the problem's name
	Detail      string // the error's text, what clients read
	Constraints []string
	Feature     string // write into this feature's spec.yml, not problems.yml
	// Shared answers Error with the shared problem Slug (x-shared-errors)
	// instead of declaring a new problem.
	Shared bool
}

// ErrExists says the problem or named error is already declared.
var ErrExists = errors.New("already declared")

var slugPattern = regexp.MustCompile(`^[a-z0-9]+(-[a-z0-9]+)*$`)

// CheckProblemDetail checks a problem error's detail text against the same
// rules as bundling: non-empty, not repeating the title, lowercase, no
// trailing punctuation.
func CheckProblemDetail(detail, title string) error {
	return problemgen.CheckDetail(detail, title)
}

// AddProblem writes p into the Backend at root, then bundles the spec to
// check it; when that fails, the file is put back as it was. It returns
// the file it wrote to.
func AddProblem(root string, p Problem) (string, error) {
	if !slugPattern.MatchString(p.Slug) {
		return "", fmt.Errorf("slug %q: use lowercase words joined by hyphens, like widget-name-taken", p.Slug)
	}
	title := p.Title
	if title == "" {
		title = titleCase(p.Slug)
	}
	err := CheckProblemDetail(p.Detail, title)
	if err != nil {
		return "", fmt.Errorf("--detail %q: %w", p.Detail, err)
	}
	on, err := layout.HasProblems(root)
	if err != nil {
		return "", err
	}
	if !on {
		return "", errors.New("the problems part is off: this backend has no " + layout.ProblemsFile)
	}
	path := filepath.Join(root, layout.ProblemsFile)
	if p.Feature != "" {
		path = filepath.Join(root, layout.FeaturesDir, p.Feature, "spec.yml")
	}
	f, err := readYAML(path)
	if err != nil {
		return "", err
	}
	original := f.bytes()
	if p.Shared {
		err = f.addSharedError(p)
	} else {
		err = f.addProblem(p)
	}
	if err != nil {
		return "", err
	}
	err = os.WriteFile(path, f.bytes(), 0o644) //nolint:gosec // source, readable like the rest of the tree
	if err != nil {
		return "", err
	}
	err = problemgen.Run(filepath.Join(root, layout.SpecFile), filepath.Join(root, layout.BundleFile), filepath.Join(root, layout.ProblemsGoFile))
	if err != nil {
		restoreErr := os.WriteFile(path, original, 0o644) //nolint:gosec // putting the file back
		return "", errors.Join(fmt.Errorf("the spec doesn't bundle with it, so %s is unchanged: %w", path, err), restoreErr)
	}
	return path, nil
}

func (f *yamlFile) addProblem(p Problem) error {
	if p.Status < 400 || p.Status > 599 {
		return fmt.Errorf("--status %d: a problem's status is a 4xx or 5xx", p.Status)
	}
	name := pascal(p.Slug)
	title := p.Title
	if title == "" {
		title = titleCase(p.Slug)
	}
	description := p.Description
	if description == "" {
		description = sentence(title)
	}
	errName := p.Error
	if errName == "" {
		errName = "Err" + name
	}
	components, componentsKey := child(f.root, "components")
	if components == nil {
		f.insertAfter(len(f.lines), "", "components:", "  schemas:")
		return f.reparseThen(func() error { return f.addProblem(p) })
	}
	schemas, schemasKey := child(components, "schemas")
	if schemas == nil {
		indent := strings.Repeat(" ", indentOf(componentsKey, components))
		err := f.appendToMapping(componentsKey, components, true, []string{indent + "schemas:"})
		if err != nil {
			return err
		}
		return f.reparseThen(func() error { return f.addProblem(p) })
	}
	if existing, _ := child(schemas, name); existing != nil {
		return fmt.Errorf("%w: %s already declares %s", ErrExists, f.path, name)
	}
	in := indentOf(schemasKey, schemas)
	at := func(depth int, s string) string { return strings.Repeat(" ", in+2*depth) + s }
	entry := []string{
		at(0, name+":"),
		at(1, "x-problem:"),
	}
	// Only what the problem's name doesn't say already.
	nameSlug, nameTitle, nameError := problemgen.Names(name, false)
	if p.Slug != nameSlug {
		entry = append(entry, at(2, "slug: "+p.Slug))
	}
	entry = append(entry, at(2, "status: "+strconv.Itoa(p.Status)))
	if title != nameTitle {
		entry = append(entry, at(2, "title: "+title))
	}
	entry = append(entry, at(2, "description: "+quote(description)))
	if errName != nameError {
		entry = append(entry, at(2, "error: "+errName))
	}
	if len(p.Constraints) > 0 {
		entry = append(entry, at(2, "constraints: ["+strings.Join(p.Constraints, ", ")+"]"))
	}
	entry = append(entry, at(2, "detail: "+quote(p.Detail)))
	return f.appendToMapping(schemasKey, schemas, true, entry)
}

func (f *yamlFile) addSharedError(p Problem) error {
	if p.Error == "" {
		return errors.New("--error is required with --shared: the named error the shared problem answers, like ErrWidgetNotFound")
	}
	shared, sharedKey := child(f.root, "x-shared-errors")
	if shared == nil {
		f.insertAfter(len(f.lines), "", "x-shared-errors:")
		return f.reparseThen(func() error { return f.addSharedError(p) })
	}
	bySlug, slugKey := child(shared, p.Slug)
	if bySlug == nil {
		indent := strings.Repeat(" ", indentOf(sharedKey, shared))
		err := f.appendToMapping(sharedKey, shared, false, []string{indent + p.Slug + ":"})
		if err != nil {
			return err
		}
		return f.reparseThen(func() error { return f.addSharedError(p) })
	}
	if existing, _ := child(bySlug, p.Error); existing != nil {
		return fmt.Errorf("%w: %s already lists %s under x-shared-errors.%s", ErrExists, f.path, p.Error, p.Slug)
	}
	in := strings.Repeat(" ", indentOf(slugKey, bySlug))
	entry := []string{in + p.Error + ": " + quote(p.Detail)}
	if len(p.Constraints) > 0 {
		entry = []string{
			in + p.Error + ":",
			in + "  detail: " + quote(p.Detail),
			in + "  constraints: [" + strings.Join(p.Constraints, ", ") + "]",
		}
	}
	return f.appendToMapping(slugKey, bySlug, false, entry)
}

// reparseThen parses the edited lines again, so the node positions match
// them, and runs next.
func (f *yamlFile) reparseThen(next func() error) error {
	again, err := parseYAML(f.path, f.bytes())
	if err != nil {
		return err
	}
	f.root = again.root
	return next()
}

// pascal turns a slug into an exported Go name: widget-name-taken →
// WidgetNameTaken.
func pascal(slug string) string {
	var b strings.Builder
	for word := range strings.SplitSeq(slug, "-") {
		if word != "" {
			b.WriteString(strings.ToUpper(word[:1]) + word[1:])
		}
	}
	return b.String()
}

// titleCase turns a slug into a title: widget-name-taken → Widget Name Taken.
func titleCase(slug string) string {
	words := strings.Split(slug, "-")
	for i, w := range words {
		if w != "" {
			words[i] = strings.ToUpper(w[:1]) + w[1:]
		}
	}
	return strings.Join(words, " ")
}

// sentence turns a title into a sentence: Widget Name Taken → Widget name
// taken.
func sentence(title string) string {
	if title == "" {
		return ""
	}
	return title[:1] + strings.ToLower(title[1:]) + "."
}
