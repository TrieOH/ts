package xslices_test

import (
	"slices"
	"testing"

	"github.com/TrieOH/ts/kit/xslices"
)

func TestUniqueKeepsTheOrderAndTheLimit(t *testing.T) {
	for _, c := range []struct {
		in    []int
		limit int
		want  []int
	}{
		{nil, 3, []int{}},
		{[]int{2, 1, 2, 3, 1}, 5, []int{2, 1, 3}},
		{[]int{1, 1, 2, 3, 4}, 3, []int{1, 2, 3}},
	} {
		got := xslices.Unique(c.in, c.limit)
		if got == nil || !slices.Equal(got, c.want) {
			t.Errorf("Unique(%v, %d) = %v, want %v", c.in, c.limit, got, c.want)
		}
	}
}
