package httpcache

import (
	"context"
	"encoding/hex"
	"fmt"
	"reflect"
	"strings"
	"uuid"
)

// Key is what a cache name can be about: an id, a number, or a word, and a
// pointer to one for an input the caller may leave out.
type Key interface {
	~string | ~int | ~int32 | ~int64 | ~[16]byte |
		*string | *int | *int32 | *int64 | *uuid.UUID
}

// Name is the name of something cached: what it is, and what it's about.
// "todo" and an id give todo:0198c2d0-…; nothing for an optional input gives
// todo:none. ts gen writes a function over it for each name in a spec.
func Name(what string, about ...any) string {
	var b strings.Builder
	b.WriteString(what)
	for _, a := range about {
		b.WriteString(":" + word(a))
	}
	return b.String()
}

func word(a any) string {
	v := reflect.ValueOf(a)
	if v.Kind() == reflect.Pointer {
		if v.IsNil() {
			return "none"
		}
		v = v.Elem()
	}
	if s, ok := reflect.TypeAssert[fmt.Stringer](v); ok {
		return s.String()
	}
	if v.Kind() == reflect.Array { // an id of a type that doesn't print itself
		raw := make([]byte, v.Len())
		reflect.Copy(reflect.ValueOf(raw), v)
		return hex.EncodeToString(raw)
	}
	return fmt.Sprint(v.Interface())
}

// NoStore keeps the response of the request in flight out of the shared cache,
// whatever its operation says: one that shows more to some callers calls it
// when it did. Nothing happens when no request is in flight.
func NoStore(ctx context.Context) {
	if s := from(ctx); s != nil {
		s.private = true
	}
}

// PurgeKind is the message that purges names for a change made outside a
// request, where Purge has no response to write them on. Whoever runs the
// shared cache takes it off the queue (the Worker, on Cloudflare); without
// one, nobody has to.
const PurgeKind = "cache.purge"

// PurgeMessage is PurgeKind's message.
type PurgeMessage struct {
	Tags []string `json:"tags"`
}

// Kind makes it something the queue carries.
func (PurgeMessage) Kind() string { return PurgeKind }

// ForCarrier says it's for whoever carries the queue (jobs.Signal).
func (PurgeMessage) ForCarrier() {}

// Purged is the message that purges the names given.
func Purged(names ...string) PurgeMessage { return PurgeMessage{Tags: names} }
