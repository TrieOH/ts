package database_test

import (
	"context"
	"encoding/json"
	"errors"
	"net"
	"strings"
	"sync/atomic"
	"testing"
	"time"
	"uuid"

	"github.com/TrieOH/ts/kit/database"
	"github.com/TrieOH/ts/kit/internal/pgtest"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgconn"
	"github.com/jackc/pgx/v5/pgxpool"
)

// tripConn counts round trips: a write that follows a read.
type tripConn struct {
	net.Conn

	trips   *atomic.Int64
	waiting atomic.Bool
}

func (c *tripConn) Write(b []byte) (int, error) {
	if !c.waiting.Swap(true) {
		c.trips.Add(1)
	}
	return c.Conn.Write(b)
}

func (c *tripConn) Read(b []byte) (int, error) {
	n, err := c.Conn.Read(b)
	if n > 0 {
		c.waiting.Store(false)
	}
	return n, err
}

func countedPool(t *testing.T) (*pgxpool.Pool, *atomic.Int64) {
	t.Helper()
	cfg := pgtest.Start(t).Config().Copy()
	cfg.MaxConns = 1
	trips := &atomic.Int64{}
	cfg.ConnConfig.DialFunc = func(ctx context.Context, network, addr string) (net.Conn, error) {
		conn, err := (&net.Dialer{}).DialContext(ctx, network, addr)
		return &tripConn{Conn: conn, trips: trips}, err
	}
	pool, err := pgxpool.NewWithConfig(t.Context(), cfg)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(pool.Close)
	err = pool.Ping(t.Context())
	if err != nil {
		t.Fatal(err)
	}
	trips.Store(0)
	return pool, trips
}

func TestBatchOnceTakesOneTripAndKeepsValues(t *testing.T) {
	pool, trips := countedPool(t)
	id, at := uuid.New(), time.Now().Truncate(time.Microsecond)
	type row struct {
		ID   uuid.UUID
		None *uuid.UUID
		At   time.Time
		Doc  json.RawMessage
		Yes  bool
		N    int
		Text string
	}
	want := row{ID: id, At: at, Doc: json.RawMessage(`{"a": 1}`), Yes: true, N: -7, Text: "it's ü"}
	var got []row
	var one int
	var tag pgconn.CommandTag
	b := &pgx.Batch{}
	b.Queue("SELECT $1::uuid, $2::uuid, $3::timestamptz, $4::jsonb, $5::bool, $6::int, $7::text FROM generate_series(1, 2)",
		id, (*uuid.UUID)(nil), &at, want.Doc, want.Yes, want.N, want.Text).Query(func(rows pgx.Rows) (err error) {
		got, err = pgx.CollectRows(rows, pgx.RowToStructByPos[row])
		return err
	})
	b.Queue("CREATE TEMP TABLE once (n int)")
	b.Queue("INSERT INTO once SELECT generate_series(1, 3)").Exec(func(ct pgconn.CommandTag) error {
		tag = ct
		return nil
	})
	b.Queue("SELECT count(*)::int FROM once").QueryRow(func(r pgx.Row) error { return r.Scan(&one) })
	err := database.BatchOnce(t.Context(), pool, b)
	if err != nil {
		t.Fatal(err)
	}
	if n := trips.Load(); n != 1 {
		t.Errorf("%d round trips, want 1", n)
	}
	if len(got) != 2 || got[1].ID != id || got[1].None != nil || !got[1].At.Equal(at) || string(got[1].Doc) != string(want.Doc) ||
		!got[1].Yes || got[1].N != -7 || got[1].Text != want.Text {
		t.Errorf("rows = %+v, want two of %+v", got, want)
	}
	if tag.RowsAffected() != 3 || one != 3 {
		t.Errorf("affected %d and counted %d, want 3 and 3", tag.RowsAffected(), one)
	}
}

func TestBatchOnceFailsWholeAndLeavesTheConnectionUsable(t *testing.T) {
	pool, _ := countedPool(t)
	_, err := pool.Exec(t.Context(), "CREATE TEMP TABLE once (n int)")
	if err != nil {
		t.Fatal(err)
	}
	ran := false
	b := &pgx.Batch{}
	b.Queue("INSERT INTO once VALUES (1)")
	b.Queue("SELECT 1/0").QueryRow(func(r pgx.Row) error { return r.Scan(new(int)) })
	b.Queue("SELECT 1").QueryRow(func(pgx.Row) error { ran = true; return nil })
	err = database.BatchOnce(t.Context(), pool, b)
	pgErr, ok := errors.AsType[*pgconn.PgError](err)
	if !ok || pgErr.Code != "22012" {
		t.Errorf("err = %v, want the division by zero", err)
	}
	if ran {
		t.Error("a query after the failure was read")
	}
	var n int
	err = pool.QueryRow(t.Context(), "SELECT count(*) FROM once").Scan(&n)
	if err != nil || n != 0 {
		t.Errorf("after the failure: %d rows, %v; want none", n, err)
	}

	b = &pgx.Batch{}
	b.Queue("SELECT 1 WHERE false").QueryRow(func(r pgx.Row) error { return r.Scan(&n) })
	err = database.BatchOnce(t.Context(), pool, b)
	if !errors.Is(err, pgx.ErrNoRows) {
		t.Errorf("a row that isn't there: %v, want ErrNoRows", err)
	}
	b = &pgx.Batch{}
	b.Queue("SELECT $1::text", struct{}{})
	err = database.BatchOnce(t.Context(), pool, b)
	if err == nil {
		t.Error("an argument it can't send was accepted")
	}
}

func TestDSNDirectTLSOnlyWhenTLSIsRequired(t *testing.T) {
	for ssl, want := range map[string]bool{"": true, "require": true, "verify-full": true, "disable": false, "prefer": false} {
		dsn := database.Config{Host: "h", SSLMode: ssl, SSLNegotiation: "direct"}.DSN()
		if strings.Contains(dsn, "sslnegotiation=direct") != want {
			t.Errorf("sslmode %q: %s", ssl, dsn)
		}
	}
	if strings.Contains((database.Config{Host: "h"}).DSN(), "sslnegotiation") {
		t.Error("the default DSN changed")
	}
}

type status string

// A model's enums are strings by another name.
func TestBatchOnceSendsEnums(t *testing.T) {
	pool, _ := countedPool(t)
	open := status("open")
	var got, pointed, none *string
	b := &pgx.Batch{}
	b.Queue(`SELECT $1::text, $2::text, $3::text`, open, &open, (*status)(nil)).QueryRow(func(r pgx.Row) error {
		return r.Scan(&got, &pointed, &none)
	})
	err := database.BatchOnce(t.Context(), pool, b)
	if err != nil {
		t.Fatal(err)
	}
	if got == nil || *got != "open" || pointed == nil || *pointed != "open" || none != nil {
		t.Errorf("got %v, %v, %v; want open twice, null", got, pointed, none)
	}
}
