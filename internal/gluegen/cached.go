package gluegen

import (
	"fmt"
	"slices"
	"strings"
	"time"

	"github.com/TrieOH/ts/internal/queries"
)

// Cached is one name of what a Backend keeps: where, and what drops it.
type Cached struct {
	Name  string   // Todo(id), or "" for a result that only expires
	Holds []string // the reads that are kept
	Drops []string // the writes that drop it
}

// ReadCached lists what the Backend at root keeps in memory and at the edge,
// by name, from its specs and its queries. What an operation says in its code
// isn't here.
func ReadCached(root string) ([]Cached, error) {
	feats, err := readFeatures(root)
	if err != nil {
		return nil, err
	}
	qs, err := queries.Read(root)
	if err != nil {
		return nil, err
	}
	names, err := cacheNames(feats, qs)
	if err != nil {
		return nil, err
	}
	by := map[string]*Cached{}
	out := make([]*Cached, 0, len(names))
	for _, n := range names {
		c := &Cached{Name: n.name}
		if len(n.about) > 0 {
			c.Name += "(" + strings.Join(n.about, ", ") + ")"
		}
		by[n.name] = c
		out = append(out, c)
	}
	for _, f := range feats {
		for _, op := range f.ops {
			for _, e := range op.tags {
				c := by[nameOf(e)]
				c.Holds = append(c.Holds, "edge: "+op.id)
			}
			for _, e := range op.purges {
				c := by[nameOf(e)]
				c.Drops = append(c.Drops, op.id)
			}
		}
	}
	for _, q := range qs {
		if q.Cache > 0 {
			holds := fmt.Sprintf("memory %s: %s", short(q.Cache), q.Name)
			if q.About == "" {
				out = append(out, &Cached{Holds: []string{holds}})
			} else {
				c := by[nameOf(q.About)]
				c.Holds = append(c.Holds, holds)
			}
		}
		for _, e := range q.Purges {
			c := by[nameOf(e)]
			c.Drops = append(c.Drops, q.Name)
		}
	}
	all := make([]Cached, 0, len(out))
	for _, c := range out {
		slices.Sort(c.Holds)
		slices.Sort(c.Drops)
		all = append(all, *c)
	}
	return all, nil
}

// short is a duration without its empty units: 1h0m0s is 1h.
func short(d time.Duration) string {
	s := d.String()
	for _, empty := range []string{"m0s", "h0m"} {
		if strings.HasSuffix(s, empty) {
			s = s[:len(s)-2]
		}
	}
	return s
}
