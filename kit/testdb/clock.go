package testdb

import (
	"context"
	"fmt"
	"testing"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"
)

// Clock decides what time it is in a database, for tests that move time.
type Clock struct {
	tb testing.TB
	// Pool is where NOW() gives the clock's time. Pools made from it with
	// Hook share the clock.
	Pool *pgxpool.Pool
}

// clockSchema holds the now() that stands in for Postgres's own. A search
// path that names pg_catalog last finds this one first.
const clockSchema = "testdb_clock"

// NewClock makes NOW() on pool's database, columns' defaults included, give
// the time Set, which starts at start. The database is back to its own time
// after the test. Only one test at a time may have a clock.
func NewClock(tb testing.TB, pool *pgxpool.Pool, start time.Time) *Clock {
	tb.Helper()
	ctx := context.Background()
	exec := func(sql string) {
		tb.Helper()
		_, err := pool.Exec(ctx, sql)
		if err != nil {
			tb.Fatalf("testdb: clock: %v", err)
		}
	}
	exec(`DROP SCHEMA IF EXISTS ` + clockSchema + ` CASCADE`)
	exec(`CREATE SCHEMA ` + clockSchema)
	exec(`CREATE TABLE ` + clockSchema + `.time (now timestamptz NOT NULL)`)
	exec(`INSERT INTO ` + clockSchema + `.time VALUES (pg_catalog.now())`)
	exec(`CREATE FUNCTION ` + clockSchema + `.now() RETURNS timestamptz LANGUAGE sql STABLE AS 'SELECT now FROM ` + clockSchema + `.time'`)

	rows, err := pool.Query(ctx, `SELECT format('ALTER TABLE %I.%I ALTER COLUMN %I SET DEFAULT ', table_schema, table_name, column_name)
		FROM information_schema.columns WHERE table_schema = 'public' AND column_default = 'now()'`)
	if err != nil {
		tb.Fatalf("testdb: clock: %v", err)
	}
	defaults, err := pgx.CollectRows(rows, pgx.RowTo[string])
	if err != nil {
		tb.Fatalf("testdb: clock: %v", err)
	}
	for _, alter := range defaults {
		exec(alter + clockSchema + `.now()`)
	}
	tb.Cleanup(func() {
		for _, alter := range defaults {
			exec(alter + `pg_catalog.now()`)
		}
		exec(`DROP SCHEMA ` + clockSchema + ` CASCADE`)
	})

	cfg := pool.Config().Copy()
	cfg.ConnConfig.RuntimeParams["search_path"] = clockSchema + ", public, pg_catalog"
	c := &Clock{tb: tb, Pool: open(tb, cfg)}
	c.Set(start)
	return c
}

// Set makes it t, as exact as Postgres keeps time: to the microsecond.
func (c *Clock) Set(t time.Time) {
	c.tb.Helper()
	_, err := c.Pool.Exec(context.Background(), fmt.Sprintf(`UPDATE %s.time SET now = $1`, clockSchema), t)
	if err != nil {
		c.tb.Fatalf("testdb: clock: %v", err)
	}
}
