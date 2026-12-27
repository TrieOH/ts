package httpcache

import (
	"net/http"
	"testing"
	"uuid"
)

func TestName(t *testing.T) {
	type kind string
	id := uuid.MustParse("0198c2d0-0000-7000-8000-000000000001")
	page := 3
	for want, got := range map[string]string{
		"todos": Name("todos"),
		"todo:0198c2d0-0000-7000-8000-000000000001":     Name("todo", id),
		"optional:0198c2d0-0000-7000-8000-000000000001": Name("optional", &id),
		"optional:none": Name("optional", (*uuid.UUID)(nil)),
		"doc:0198c2d0-0000-7000-8000-000000000001:terms:3": Name("doc", id, kind("terms"), &page),
		"other:0198c2d000007000800000000000000a":           Name("other", [16]byte{0x01, 0x98, 0xc2, 0xd0, 0, 0, 0x70, 0, 0x80, 0, 0, 0, 0, 0, 0, 0x0a}),
	} {
		if got != want {
			t.Errorf("got %q, want %q", got, want)
		}
	}
}

// One caller sees more than the others: its response stays out of the shared
// cache though the operation is shared.
func TestNoStore(t *testing.T) {
	rec := serve(Shared(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		Tag(r.Context(), "org:1")
		NoStore(r.Context())
		w.WriteHeader(http.StatusOK)
	})))
	if got := rec.Header().Get("Cache-Control"); got != Private {
		t.Errorf("Cache-Control = %q, want %q", got, Private)
	}
	if rec.Header().Get("CDN-Cache-Control") != "" || rec.Header().Get(TagHeader) != "" {
		t.Errorf("a private view reached the shared cache: %v", rec.Header())
	}
	NoStore(t.Context()) // outside a request it does nothing
}
