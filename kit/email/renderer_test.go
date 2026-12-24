package email_test

import (
	"testing"
	"testing/fstest"

	"github.com/TrieOH/ts/kit/email"
)

func TestRendererFillsAndEscapes(t *testing.T) {
	r := email.NewRenderer(fstest.MapFS{"emails/hi.html": {Data: []byte("<p>{{.Name}}</p>")}}, "emails/*.html")
	got, err := r.Render("hi.html", map[string]string{"Name": "<b>Ana</b>"})
	if err != nil || got != "<p>&lt;b&gt;Ana&lt;/b&gt;</p>" {
		t.Errorf("Render = %q, %v", got, err)
	}
	for name, data := range map[string]any{"missing.html": nil, "hi.html": map[string]string{}} {
		_, err = r.Render(name, data)
		if err == nil {
			t.Errorf("%s with %v rendered", name, data)
		}
	}
}

func TestNewRendererPanicsOnABrokenTemplate(t *testing.T) {
	defer func() {
		if recover() == nil {
			t.Error("a broken template was accepted")
		}
	}()
	email.NewRenderer(fstest.MapFS{"emails/bad.html": {Data: []byte("{{.Name")}}, "emails/*.html")
}
