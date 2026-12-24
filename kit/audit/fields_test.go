package audit

import (
	"encoding/json"
	"reflect"
	"strings"
	"testing"
	"time"
	"uuid"
)

func stored(t *testing.T, before, after Fields, allowed ...string) (b, a map[string]any) {
	t.Helper()
	rawBefore, rawAfter, err := Stored(before, after, allowed)
	if err != nil {
		t.Fatal(err)
	}
	read := func(raw *json.RawMessage) (out map[string]any) {
		if raw == nil {
			return nil
		}
		err := json.Unmarshal(*raw, &out)
		if err != nil {
			t.Fatal(err)
		}
		return out
	}
	return read(rawBefore), read(rawAfter)
}

func TestOnlyWhatChangedIsStored(t *testing.T) {
	before, after := stored(t,
		Fields{"name": "old", "same": 1, "gone": nil},
		Fields{"name": "new", "same": 1, "secret": "s3cret", "unset": nil},
		"name", "same")
	if want := (map[string]any{"name": "old", "gone": nil}); !reflect.DeepEqual(before, want) {
		t.Errorf("before = %v, want %v", before, want)
	}
	if want := (map[string]any{"name": "new", "secret": Redacted, "unset": nil}); !reflect.DeepEqual(after, want) {
		t.Errorf("after = %v, want %v", after, want)
	}
	before, after = stored(t, nil, Fields{"same": 1}, "same")
	if before != nil || after["same"] != 1.0 {
		t.Errorf("one side: %v -> %v, want all of it", before, after)
	}
}

func TestPlainValues(t *testing.T) {
	type role string
	id := uuid.New()
	at := time.Date(2026, 12, 21, 7, 0, 0, 0, time.FixedZone("BRT", -3*60*60))
	for name, tc := range map[string]struct{ value, want any }{
		"a string":            {"ci\x00\xff", "ci"},
		"a string type":       {role("admin"), "admin"},
		"an integer":          {new(3), 3.0},
		"a bool":              {true, true},
		"an id":               {&id, id.String()},
		"a time, in UTC":      {at, "2026-12-21T10:00:00Z"},
		"nothing":             {nil, nil},
		"a nil pointer":       {(*time.Time)(nil), nil},
		"a list":              {[]role{"a", "12345678909"}, []any{"a", Redacted}},
		"no list":             {[]string(nil), nil},
		"a map":               {map[string]any{"token": "abc"}, Redacted},
		"a struct":            {struct{ Token string }{"abc"}, Redacted},
		"raw JSON":            {json.RawMessage(`{"token":"abc"}`), Redacted},
		"a list of documents": {[]any{"a", map[string]any{"token": "abc"}}, Redacted},
	} {
		t.Run(name, func(t *testing.T) {
			_, after := stored(t, nil, Fields{"value": tc.value}, "value")
			if !reflect.DeepEqual(after["value"], tc.want) {
				t.Errorf("got %#v, want %#v", after["value"], tc.want)
			}
		})
	}
}

func TestClean(t *testing.T) {
	for _, id := range []string{"123.456.789-09", "12345678909", "12.345.678/0001-95", "12345678000195", "12.ABC.345/01DE-35"} {
		if s := Clean("x " + id + " y"); s != "x "+Redacted+" y" {
			t.Errorf("Clean(%q) = %q", id, s)
		}
	}
	if s := Clean("App 2026, sala 12"); s != "App 2026, sala 12" {
		t.Errorf("an ordinary name was changed: %q", s)
	}
	if s := Clean(strings.Repeat("é", 400)); s != strings.Repeat("é", 300)+"…" {
		t.Errorf("a long text came out as %d runes", len([]rune(s)))
	}
}
