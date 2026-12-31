package httpjobs_test

import (
	"bytes"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"strconv"
	"sync"
	"testing"
	"time"

	"github.com/TrieOH/ts/kit/jobs"
	"github.com/TrieOH/ts/kit/jobs/httpjobs"
	"github.com/TrieOH/ts/kit/jobs/jobstest"
)

func TestQueue(t *testing.T) {
	jobstest.Check(t, func(t *testing.T) jobstest.Provider {
		t.Helper()
		outside := &outside{}
		srv := httptest.NewServer(outside)
		t.Cleanup(srv.Close)
		return jobstest.Provider{Open: func() jobs.Queue {
			q, err := httpjobs.NewQueue(srv.URL, "secret")
			if err != nil {
				t.Fatal(err)
			}
			outside.deliverTo(q)
			return q
		}}
	})
}

// outside is the queue at the other end: it holds what is POSTed to it, and
// delivers it until the answer is that it's over.
type outside struct {
	mu sync.Mutex
	to *httpjobs.Queue
}

func (o *outside) deliverTo(q *httpjobs.Queue) {
	o.mu.Lock()
	defer o.mu.Unlock()
	o.to = q
}

func (o *outside) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	body, _ := io.ReadAll(r.Body)
	delay, _ := strconv.Atoi(r.Header.Get(httpjobs.DelayHeader))
	o.later(time.Duration(delay)*time.Second, body, 1)
	w.WriteHeader(http.StatusAccepted)
}

func (o *outside) later(wait time.Duration, body []byte, attempt int) {
	time.AfterFunc(wait, func() { o.deliver(body, attempt) })
}

func (o *outside) deliver(body []byte, attempt int) {
	o.mu.Lock()
	handler := o.to.Handler()
	o.mu.Unlock()
	if handler == nil { // nobody is up
		o.later(10*time.Millisecond, body, attempt)
		return
	}
	req := httptest.NewRequest(http.MethodPost, httpjobs.Path, bytes.NewReader(body)) //nolint:noctx // it outlives the test's
	req.Header.Set(httpjobs.SecretHeader, "secret")
	req.Header.Set(httpjobs.AttemptHeader, strconv.Itoa(attempt))
	rec := httptest.NewRecorder()
	handler.ServeHTTP(rec, req)
	var out httpjobs.Outcome
	_ = json.Unmarshal(rec.Body.Bytes(), &out)
	if out.Outcome == jobs.Retry {
		o.later(time.Duration(out.RetryAfterSeconds)*time.Second, body, attempt+1)
	}
}
