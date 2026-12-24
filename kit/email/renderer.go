package email

import (
	"html/template"
	"io/fs"
	"strings"
)

// Renderer fills a Backend's HTML email templates, named by their file.
type Renderer struct{ templates *template.Template }

// NewRenderer parses the templates in files that match pattern
// ("emails/*.html"). It panics on a broken one, so it fails the boot rather
// than the first send.
func NewRenderer(files fs.FS, pattern string) Renderer {
	return Renderer{template.Must(template.New("").Option("missingkey=error").ParseFS(files, pattern))}
}

// Render is the template in the file name, filled with data.
func (r Renderer) Render(name string, data any) (string, error) {
	var b strings.Builder
	err := r.templates.ExecuteTemplate(&b, name, data)
	if err != nil {
		return "", err
	}
	return b.String(), nil
}
