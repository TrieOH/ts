package testdb_test

import (
	"errors"
	"testing"
	"time"

	"github.com/TrieOH/ts/kit/testdb"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"
)

func notes(t *testing.T) *pgxpool.Pool {
	t.Helper()
	pool := testdb.Postgres(t, "")
	_, err := pool.Exec(t.Context(), `CREATE TABLE IF NOT EXISTS notes (text text, created_at timestamptz NOT NULL DEFAULT now())`)
	if err != nil {
		t.Fatal(err)
	}
	return pool
}

func TestHookSeesAndFailsQueries(t *testing.T) {
	down := errors.New("connection reset")
	var seen []string
	var fail string
	pool := testdb.Hook(t, notes(t), func(sql string) error {
		seen = append(seen, sql)
		if sql == fail {
			return down
		}
		return nil
	})
	const insert = `INSERT INTO notes (text) VALUES ('a')`

	// A query that fails in a transaction leaves it able to roll back.
	fail = insert
	err := pgx.BeginFunc(t.Context(), pool, func(tx pgx.Tx) error {
		_, err := tx.Exec(t.Context(), insert)
		return err
	})
	if !errors.Is(err, down) {
		t.Fatalf("got %v, want %v", err, down)
	}
	batch := &pgx.Batch{}
	batch.Queue(`SELECT 1`)
	batch.Queue(insert)
	err = pool.SendBatch(t.Context(), batch).Close()
	if !errors.Is(err, down) {
		t.Fatalf("batch: got %v, want %v", err, down)
	}

	fail = ""
	_, err = pool.Exec(t.Context(), insert)
	if err != nil {
		t.Fatal(err)
	}
	var n int
	err = pool.QueryRow(t.Context(), `SELECT count(*) FROM notes`).Scan(&n)
	if err != nil || n != 1 {
		t.Fatalf("%d notes, %v; want only the insert that didn't fail", n, err)
	}
	want := []string{"begin", insert, "rollback", `SELECT 1`, insert, insert, `SELECT count(*) FROM notes`}
	if len(seen) != len(want) {
		t.Fatalf("saw %q, want %q", seen, want)
	}
	for i := range want {
		if seen[i] != want[i] {
			t.Errorf("query %d is %q, want %q", i, seen[i], want[i])
		}
	}
}

func TestClockMovesNow(t *testing.T) {
	pool := notes(t)
	start := time.Date(2030, 1, 2, 3, 4, 5, 0, time.UTC)
	t.Run("in the test", func(t *testing.T) {
		clock := testdb.NewClock(t, pool, start)
		for _, now := range []time.Time{start, start.Add(-time.Hour), start.Add(time.Hour)} {
			clock.Set(now)
			var asked, stamped time.Time
			err := clock.Pool.QueryRow(t.Context(), `INSERT INTO notes (text) VALUES ('b') RETURNING NOW(), created_at`).Scan(&asked, &stamped)
			if err != nil {
				t.Fatal(err)
			}
			if !asked.Equal(now) || !stamped.Equal(now) {
				t.Errorf("NOW() is %v and the default %v, want %v", asked, stamped, now)
			}
		}
	})
	var asked, stamped time.Time
	err := pool.QueryRow(t.Context(), `INSERT INTO notes (text) VALUES ('c') RETURNING NOW(), created_at`).Scan(&asked, &stamped)
	if err != nil {
		t.Fatal(err)
	}
	if since := time.Since(stamped).Abs(); since > time.Hour || !asked.Equal(stamped) {
		t.Errorf("after the test it is still %v and %v", asked, stamped)
	}
}
