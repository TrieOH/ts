package jobs

import "context"

// Queue takes jobs and hands them back to run, wherever it keeps them in
// between. One can replace another without the rest of a backend noticing:
// jobstest.Check has what each of them must do.
//
// Jobs can be queued before Start, with a delay of any length. A limit of what
// is behind the queue is for the queue to solve.
type Queue interface {
	DelayedEnqueuer
	// Start begins handing jobs to r.Handle, and does what it answers.
	Start(r *Registry)
	// Stop takes no more jobs, and waits for the running ones until ctx is
	// done.
	Stop(ctx context.Context) error
}
