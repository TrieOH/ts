// Package httpjobs carries lib/jobs over plain HTTP, for when something
// outside the process queues and schedules the work:
//
//   - Enqueuer POSTs each job's Envelope as JSON to a URL. Whatever answers
//     there (a queue producer) owns delivery and retries. A delayed job
//     carries its delay in the DelayHeader, in whole seconds. A POST that
//     fails outright or answers 5xx is tried again a couple of times, so a
//     blip on the way to the queue doesn't lose the job.
//   - Handler serves Path: it receives one Envelope per POST, from the queue
//     consumer or a scheduler, with the delivery's attempt and dead-letter
//     flag in headers, hands it to jobs.Registry.Handle and answers with the
//     Outcome (done, retry after N seconds, drop). The consumer applies it
//     and decides nothing itself.
//
// The Envelope and the Outcome are the whole contract, so any queue that can
// POST JSON can sit in between. Mount Handler only where the outside world
// cannot reach it.
package httpjobs

import (
	"bytes"
	"context"
	"crypto/subtle"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"strconv"
	"time"

	"github.com/TrieOH/ts/kit/jobs"

	"go.opentelemetry.io/contrib/instrumentation/net/http/otelhttp"
)

// Path is where Handler is mounted. It must not collide with any API
// route: Univents has its own /events resource.
const Path = "/_jobs"

// DelayHeader carries a delayed job's delay, in whole seconds, to the queue
// producer.
const DelayHeader = "Job-Delay-Seconds"

// AttemptHeader carries a delivery's attempt, 1 on the first, from the
// queue consumer.
const AttemptHeader = "Job-Attempt"

// DeadHeader is "true" on a delivery from the dead-letter queue: the queue
// gave up redelivering the job, and only its give-up runs.
const DeadHeader = "Job-Dead"

// SecretHeader carries the jobs secret on a delivery to Path, from the
// queue consumer.
const SecretHeader = "Jobs-Secret"

// maxEnvelopeBytes bounds one Envelope.
const maxEnvelopeBytes = 1 << 20

// enqueueTimeout bounds one enqueue POST.
const enqueueTimeout = 10 * time.Second

// retryBackoff is the wait before each retry of a failed enqueue POST: three
// tries in all.
var retryBackoff = []time.Duration{200 * time.Millisecond, 800 * time.Millisecond}

type Enqueuer struct {
	url    string
	client *http.Client
}

var _ jobs.DelayedEnqueuer = (*Enqueuer)(nil)

// New builds an Enqueuer that POSTs to url.
func New(url string) (*Enqueuer, error) {
	if url == "" {
		return nil, errors.New("httpjobs: enqueue URL is required")
	}
	// otelhttp: the POST is a client span of whatever enqueued the job.
	client := &http.Client{Timeout: enqueueTimeout, Transport: otelhttp.NewTransport(http.DefaultTransport)}
	return &Enqueuer{url: url, client: client}, nil
}

func (e *Enqueuer) Enqueue(ctx context.Context, job jobs.Job) error {
	return e.post(ctx, job, 0)
}

// EnqueueAfter POSTs the job with its delay, rounded up to whole seconds;
// the queue holds the message until then.
func (e *Enqueuer) EnqueueAfter(ctx context.Context, job jobs.Job, delay time.Duration) error {
	if delay > jobs.MaxDelay {
		return jobs.ErrDelayTooLong
	}
	return e.post(ctx, job, wholeSeconds(delay))
}

// wholeSeconds rounds d up to whole seconds, what the headers carry.
func wholeSeconds(d time.Duration) time.Duration {
	return (d + time.Second - 1).Truncate(time.Second)
}

func (e *Enqueuer) post(ctx context.Context, job jobs.Job, delay time.Duration) error {
	env, err := jobs.Encode(ctx, job)
	if err != nil {
		return err
	}
	env.Ready = env.Ready.Add(delay)
	body, err := json.Marshal(env)
	if err != nil {
		return fmt.Errorf("httpjobs: encode envelope: %w", err)
	}
	for attempt := 0; ; attempt++ {
		retry, err := e.send(ctx, body, delay)
		if err == nil {
			return nil
		}
		if !retry || attempt == len(retryBackoff) {
			return fmt.Errorf("httpjobs: enqueue %s: %w", env.Kind, err)
		}
		select {
		case <-ctx.Done():
			return fmt.Errorf("httpjobs: enqueue %s: %w", env.Kind, errors.Join(err, ctx.Err()))
		case <-time.After(retryBackoff[attempt]):
		}
	}
}

// send makes one enqueue POST. retry reports whether a failure is worth
// another try: a transport error or a 5xx is, a 4xx never succeeds.
func (e *Enqueuer) send(ctx context.Context, body []byte, delay time.Duration) (retry bool, err error) {
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, e.url, bytes.NewReader(body))
	if err != nil {
		return false, fmt.Errorf("build request: %w", err)
	}
	req.Header.Set("Content-Type", "application/json")
	if delay > 0 {
		req.Header.Set(DelayHeader, strconv.FormatInt(int64(delay/time.Second), 10))
	}
	resp, err := e.client.Do(req)
	if err != nil {
		return ctx.Err() == nil, err
	}
	defer func() { _ = resp.Body.Close() }()
	_, _ = io.Copy(io.Discard, io.LimitReader(resp.Body, maxEnvelopeBytes))
	if resp.StatusCode/100 != 2 {
		return resp.StatusCode >= 500, fmt.Errorf("status %d", resp.StatusCode)
	}
	return false, nil
}

// Outcome is Handler's answer to a delivery: the jobs.Result, which the
// queue consumer applies as it stands.
type Outcome struct {
	Outcome           jobs.Outcome `json:"outcome"`
	RetryAfterSeconds int64        `json:"retry_after_seconds,omitempty"`
}

// Handler hands the posted Envelope to registry.Handle, with the delivery's
// AttemptHeader and DeadHeader, and answers 200 with its Outcome. With a
// secret set, a delivery must carry it in SecretHeader or it's refused
// (401); the queue consumer sends it. A body that isn't an Envelope is a
// 400, which the consumer drops.
func Handler(registry *jobs.Registry, secret string) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method != http.MethodPost {
			w.WriteHeader(http.StatusMethodNotAllowed)
			return
		}
		if secret != "" && subtle.ConstantTimeCompare([]byte(r.Header.Get(SecretHeader)), []byte(secret)) != 1 {
			w.WriteHeader(http.StatusUnauthorized)
			return
		}
		raw, err := io.ReadAll(io.LimitReader(r.Body, maxEnvelopeBytes))
		if err != nil {
			http.Error(w, "read envelope", http.StatusBadRequest)
			return
		}
		var env jobs.Envelope
		err = json.Unmarshal(raw, &env)
		if err != nil || env.Kind == "" {
			http.Error(w, "decode envelope", http.StatusBadRequest)
			return
		}
		attempt, _ := strconv.Atoi(r.Header.Get(AttemptHeader))
		res := registry.Handle(r.Context(), jobs.Delivery{
			Envelope: env,
			Attempt:  attempt,
			Dead:     r.Header.Get(DeadHeader) == "true",
		})
		out := Outcome{Outcome: res.Outcome}
		if res.Outcome == jobs.Retry {
			out.RetryAfterSeconds = int64(wholeSeconds(res.After) / time.Second)
		}
		w.Header().Set("Content-Type", "application/json")
		_ = json.NewEncoder(w).Encode(out)
	})
}
