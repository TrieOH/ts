package httpserver

import (
	"bytes"
	"context"
	"io"
	"net/http"
	"strings"
)

// RawRequest is a request as it was received, kept for webhook signature
// verification: the signature covers the exact body bytes, before the
// strict server decodes and any re-encoding could change them.
type RawRequest struct {
	Req  *http.Request
	Body []byte
}

type rawRequestKey struct{}

// CaptureRawBody returns a middleware that, for paths under prefix, reads
// the body into the context (RawRequestFrom) and restores r.Body so the
// strict server can still decode it. Other paths pass through untouched.
// Pass it to the generated Mount, whose middlewares run before decoding:
//
//	openapi.Mount(r, srv, chains, httpserver.CaptureRawBody("/webhooks/"))
//
// A body that can't be read is passed on without a capture, so the handler
// sees RawRequestFrom return nil and answers the error it chooses.
func CaptureRawBody(prefix string) func(http.Handler) http.Handler {
	return func(next http.Handler) http.Handler {
		return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			if strings.HasPrefix(r.URL.Path, prefix) {
				body, err := io.ReadAll(r.Body)
				if err == nil {
					r.Body = io.NopCloser(bytes.NewReader(body))
					ctx := context.WithValue(r.Context(), rawRequestKey{}, &RawRequest{Req: r, Body: body})
					r = r.WithContext(ctx)
				}
			}
			next.ServeHTTP(w, r)
		})
	}
}

// RawRequestFrom returns the request CaptureRawBody kept, or nil when it
// didn't run for this request.
func RawRequestFrom(ctx context.Context) *RawRequest {
	c, _ := ctx.Value(rawRequestKey{}).(*RawRequest)
	return c
}
