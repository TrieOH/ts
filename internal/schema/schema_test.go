package schema_test

import (
	"maps"
	"os"
	"path/filepath"
	"testing"

	"github.com/TrieOH/ts/internal/schema"
)

func read(t *testing.T, migrations ...string) map[string]schema.Constraint {
	t.Helper()
	dir := t.TempDir()
	for i, sql := range migrations {
		err := os.WriteFile(filepath.Join(dir, string(rune('1'+i))+".sql"), []byte(sql), 0o600)
		if err != nil {
			t.Fatal(err)
		}
	}
	got, err := schema.Read(dir)
	if err != nil {
		t.Fatal(err)
	}
	return got
}

// What Read has to find is what Postgres 19 answered after it ran these same
// migrations.
func TestReadFindsWhatPostgresHas(t *testing.T) {
	got := read(t, `-- +goose Up
CREATE TABLE people (
    id UUID PRIMARY KEY,
    email TEXT NOT NULL UNIQUE CHECK (email <> 'unique, check (x)'),
    age INT CHECK (age > 0) CHECK (age < 200),
    low INT, high INT,
    role TEXT DEFAULT 'check' NOT NULL, -- a comment; with UNIQUE (role)
    "note" TEXT CONSTRAINT note_ok CHECK (length(note) < 10) UNIQUE,
    UNIQUE (low, high),
    UNIQUE (high) , UNIQUE NULLS NOT DISTINCT (role, age),
    CHECK (low < high),
    CHECK (low > 0),
    CHECK (low + high > 0),
    CONSTRAINT named_check CHECK (role IN ('a', 'b;c', 'it''s, UNIQUE'))
);
CREATE TABLE a_very_long_table_name_that_goes_on_and_on (
    a_rather_long_column_name_as_well INT UNIQUE,
    another_rather_long_column_name INT CHECK (another_rather_long_column_name > 0),
    UNIQUE (a_rather_long_column_name_as_well, another_rather_long_column_name)
);
CREATE TABLE bookings (
    id INT PRIMARY KEY, person UUID REFERENCES people (id) ON DELETE CASCADE, room INT, during INT4RANGE,
    host UUID, guest UUID,
    FOREIGN KEY (host) REFERENCES people (id),
    EXCLUDE USING gist (during WITH &&),
    UNIQUE (person, room)
);
/* CREATE TABLE ghost (id INT UNIQUE); */
CREATE UNIQUE INDEX one_room ON bookings (room) WHERE guest IS NULL;
CREATE INDEX plain ON bookings (host);
-- +goose StatementBegin
CREATE FUNCTION f() RETURNS trigger LANGUAGE plpgsql AS $x$ BEGIN CREATE TABLE inner_t (id INT UNIQUE); RETURN NEW; END; $x$;
-- +goose StatementEnd
-- +goose Down
DROP TABLE people;
`, `-- +goose Up
ALTER TABLE people ADD COLUMN phone TEXT UNIQUE CHECK (phone <> ''), ADD CHECK (age <> 13), ADD UNIQUE (phone, email);
ALTER TABLE people ADD COLUMN IF NOT EXISTS phone TEXT UNIQUE;
ALTER TABLE people DROP COLUMN high;
ALTER TABLE people RENAME COLUMN low TO lowest;
ALTER TABLE people ADD CHECK (lowest < 5), ADD CONSTRAINT late UNIQUE (lowest);
ALTER TABLE people RENAME TO persons;
ALTER TABLE persons ADD UNIQUE (age);
ALTER TABLE bookings DROP COLUMN guest, DROP CONSTRAINT bookings_person_room_key;
CREATE UNIQUE INDEX soon ON bookings (host, room);
ALTER TABLE bookings ADD CONSTRAINT from_index UNIQUE USING INDEX soon;
CREATE TABLE gone (id INT UNIQUE); CREATE TABLE gone2 (id INT UNIQUE);
DROP TABLE IF EXISTS gone, gone2;
CREATE TABLE x (a INT UNIQUE, b INT UNIQUE);
CREATE UNIQUE INDEX i1 ON x (a, b); CREATE UNIQUE INDEX i2 ON x (b, (a + 1));
DROP INDEX i1, i2;
ALTER INDEX x_a_key RENAME TO x_a_mine;
ALTER TABLE x ADD UNIQUE (a);
ALTER TABLE x RENAME CONSTRAINT x_b_key TO x_b_mine;
`)
	type found struct {
		table string
		kind  schema.Kind
	}
	const long = "a_very_long_table_name_that_goes_on_and_on"
	want := map[string]found{
		"a_very_long_table_name_that__another_rather_long_column_n_check": {long, schema.Check},
		"a_very_long_table_name_that_g_a_rather_long_column_name_as__key": {long, schema.Unique},
		"a_very_long_table_name_that_g_a_rather_long_column_name_as_key1": {long, schema.Unique},

		"bookings_during_excl": {"bookings", schema.Exclude},
		"bookings_host_fkey":   {"bookings", schema.ForeignKey},
		"bookings_person_fkey": {"bookings", schema.ForeignKey},
		"bookings_pkey":        {"bookings", schema.PrimaryKey},
		"from_index":           {"bookings", schema.Unique},
		"plain":                {"bookings", schema.Index},

		"late":                   {"persons", schema.Unique},
		"named_check":            {"persons", schema.Check},
		"note_ok":                {"persons", schema.Check},
		"people_age_check":       {"persons", schema.Check},
		"people_age_check1":      {"persons", schema.Check},
		"people_age_check2":      {"persons", schema.Check},
		"people_email_check":     {"persons", schema.Check},
		"people_email_key":       {"persons", schema.Unique},
		"people_low_check":       {"persons", schema.Check},
		"people_lowest_check":    {"persons", schema.Check},
		"people_note_key":        {"persons", schema.Unique},
		"people_phone_check":     {"persons", schema.Check},
		"people_phone_email_key": {"persons", schema.Unique},
		"people_phone_key":       {"persons", schema.Unique},
		"people_pkey":            {"persons", schema.PrimaryKey},
		"people_role_age_key":    {"persons", schema.Unique},
		"persons_age_key":        {"persons", schema.Unique},

		"x_a_key":  {"x", schema.Unique},
		"x_a_mine": {"x", schema.Unique},
		"x_b_mine": {"x", schema.Unique},
	}
	have := map[string]found{}
	for name, c := range got {
		have[name] = found{c.Table, c.Kind}
	}
	if !maps.Equal(have, want) {
		for name := range want {
			if have[name] != want[name] {
				t.Errorf("%s = %v, want %v", name, have[name], want[name])
			}
		}
		for name := range have {
			if _, ok := want[name]; !ok {
				t.Errorf("%s isn't there in Postgres", name)
			}
		}
	}
}

func TestReadSaysWhatAConstraintIs(t *testing.T) {
	got := read(t, `-- +goose Up
CREATE TABLE events (id UUID PRIMARY KEY, token TEXT UNIQUE);
CREATE TABLE members (event_id UUID REFERENCES events (id), role TEXT, CONSTRAINT known_role CHECK (role IN ('admin',
    'staff')));
`, `-- +goose Up
ALTER TABLE members RENAME COLUMN role TO job;
`)
	if c := got["members_event_id_fkey"]; c.References != "events" || c.NeedsError() {
		t.Errorf("members_event_id_fkey = %+v, want a reference to events that needs no error", c)
	}
	if c := got["known_role"]; c.Text != "CHECK (job IN ('admin',\n    'staff'))" || c.Unnamed || !c.NeedsError() || c.File != "1.sql" {
		t.Errorf("known_role = %+v, want its whole check, on the renamed column", c)
	}
	if c := got["events_token_key"]; !c.Unnamed || !c.NeedsError() {
		t.Errorf("events_token_key = %+v, want one that Postgres named", c)
	}
}

func TestReadWithoutMigrations(t *testing.T) {
	got, err := schema.Read(filepath.Join(t.TempDir(), "none"))
	if err != nil || len(got) != 0 {
		t.Fatalf("got %v, %v; want nothing", got, err)
	}
}
