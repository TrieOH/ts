package commit_test

import (
	"context"
	"slices"
	"testing"

	"github.com/TrieOH/ts/kit/commit"
)

func TestAfterWaitsForTheCommit(t *testing.T) {
	var ran []string
	do := func(ctx context.Context, what string) { commit.After(ctx, func() { ran = append(ran, what) }) }

	do(t.Context(), "outside")
	inside, release := commit.Hold(t.Context())
	do(inside, "first")
	do(inside, "second")
	do(commit.Now(inside), "at once")
	if want := []string{"outside", "at once"}; !slices.Equal(ran, want) || !commit.Waiting(inside) || commit.Waiting(commit.Now(inside)) {
		t.Fatalf("before the commit %v ran, want %v", ran, want)
	}
	release()
	release()
	if want := []string{"outside", "at once", "first", "second"}; !slices.Equal(ran, want) {
		t.Fatalf("after the commit %v ran, want %v, each once", ran, want)
	}

	rolledBack, _ := commit.Hold(t.Context())
	do(rolledBack, "never")
	if slices.Contains(ran, "never") {
		t.Fatal("work of a transaction that rolled back ran")
	}
}
