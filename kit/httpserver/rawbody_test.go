package httpserver

import (
	"bytes"
	"io"
	"net/http"
	"net/http/httptest"
	"testing"
)

// serveCaptured runs req through CaptureRawBody("/webhooks/") and returns
// what the next handler saw: the capture and the body it could still read.
func serveCaptured(t *testing.T, req *http.Request) (*RawRequest, []byte) {
	t.Helper()
	var captured *RawRequest
	var decoded []byte
	next := http.HandlerFunc(func(_ http.ResponseWriter, r *http.Request) {
		captured = RawRequestFrom(r.Context())
		decoded, _ = io.ReadAll(r.Body)
	})
	CaptureRawBody("/webhooks/")(next).ServeHTTP(httptest.NewRecorder(), req)
	return captured, decoded
}

// For a path under the prefix the exact body bytes and the request
// (headers included) are captured, and r.Body is restored for the decode.
func TestCaptureRawBody_CapturesAndRestoresBody(t *testing.T) {
	body := []byte(`{"intent_id":"1f6a0a6c-0d4b-4b5a-9f0e-7f1c3d2b4a5e","event_type":"payment.succeeded"}`)
	req := httptest.NewRequestWithContext(t.Context(), http.MethodPost, "/webhooks/payssage", bytes.NewReader(body))
	req.Header.Set("X-Payssage-Signature", "deadbeef")

	captured, decoded := serveCaptured(t, req)

	if captured == nil {
		t.Fatal("capture missing for a /webhooks/ path")
	}
	if !bytes.Equal(captured.Body, body) {
		t.Fatalf("captured body = %q, want %q", captured.Body, body)
	}
	if captured.Req.Header.Get("X-Payssage-Signature") != "deadbeef" {
		t.Fatal("captured request lost the signature header")
	}
	if !bytes.Equal(decoded, body) {
		t.Fatalf("r.Body not restored for the decode: %q", decoded)
	}
}

// Outside the prefix it captures nothing and leaves the body alone: it runs
// on every route.
func TestCaptureRawBody_SkipsOtherPaths(t *testing.T) {
	body := []byte(`{"hello":"world"}`)
	req := httptest.NewRequestWithContext(t.Context(), http.MethodPost, "/events", bytes.NewReader(body))

	captured, decoded := serveCaptured(t, req)

	if captured != nil {
		t.Fatalf("capture should be nil outside /webhooks/, got %+v", captured)
	}
	if !bytes.Equal(decoded, body) {
		t.Fatalf("body changed for a non-webhook path: %q", decoded)
	}
}
