package httpjobs

import (
	"context"
	"net/http"
	"sync"
	"time"

	"github.com/TrieOH/ts/kit/jobs"
)

// Queue is a queue outside the process, reached with an Enqueuer, that
// delivers to Handler.
type Queue struct {
	out    *Enqueuer
	secret string

	mu      sync.RWMutex
	handler http.Handler // nil until Start
}

var _ jobs.Queue = (*Queue)(nil)

// NewQueue queues on url, and wants secret on every delivery if there is one.
func NewQueue(url, secret string) (*Queue, error) {
	out, err := New(url)
	if err != nil {
		return nil, err
	}
	return &Queue{out: out, secret: secret}, nil
}

func (q *Queue) Enqueue(ctx context.Context, job jobs.Job) error { return q.out.Enqueue(ctx, job) }

// EnqueueAfter goes over jobs.MaxDelay in hops.
func (q *Queue) EnqueueAfter(ctx context.Context, job jobs.Job, delay time.Duration) error {
	return jobs.EnqueueLater(ctx, q.out, job, delay, jobs.MaxDelay)
}

func (q *Queue) Start(r *jobs.Registry) {
	r.Hop(q.out, jobs.MaxDelay)
	q.mu.Lock()
	defer q.mu.Unlock()
	q.handler = Handler(r, q.secret)
}

// Stop does nothing: the server that has the Handler waits for its requests.
func (q *Queue) Stop(context.Context) error { return nil }

// Handler is what to mount at Path, nil before Start.
func (q *Queue) Handler() http.Handler {
	q.mu.RLock()
	defer q.mu.RUnlock()
	return q.handler
}
