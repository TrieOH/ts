package inprocess_test

import (
	"testing"

	"github.com/TrieOH/ts/kit/jobs"
	"github.com/TrieOH/ts/kit/jobs/inprocess"
	"github.com/TrieOH/ts/kit/jobs/jobstest"
)

func TestQueue(t *testing.T) {
	jobstest.Check(t, func(*testing.T) jobstest.Provider {
		return jobstest.Provider{InMemory: true, Open: func() jobs.Queue { return inprocess.New(inprocess.Options{}) }}
	})
}
