package database

import (
	"context"
	"fmt"
	"log/slog"
	"sync/atomic"
	"time"

	"github.com/TrieOH/ts/kit/telemetry"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"
)

const (
	// statsDB is where Neon installs pg_stat_statements and its own counters.
	statsDB = "postgres"
	// awakeFor is how long after a query Neon is surely still awake. It
	// suspends after 5 minutes.
	awakeFor     = 4 * time.Minute
	statsTimeout = 5 * time.Second
	// maxStatsQueries bounds the log lines of one save.
	maxStatsQueries = 50
)

// lastUse is when a pooled connection was last given back, in Unix
// nanoseconds.
var lastUse atomic.Int64

func markUse() { lastUse.Store(time.Now().UnixNano()) }

func usedWithin(d time.Duration) bool {
	last := lastUse.Load()
	return last != 0 && time.Since(time.Unix(0, last)) < d
}

// SaveStats logs what Neon measured since it woke: one "database query
// stats" line per query and one "database stats" line. Neon forgets them when
// it suspends, so a Backend calls it once, as it stops. It does nothing when
// logs aren't exported or when Neon may already be asleep, so it never wakes
// it. A database without the statistics, like a local one, is skipped.
//
// The numbers are totals since the line's "since", not since the last save:
// two containers stopping in a row report the same calls.
func SaveStats(ctx context.Context, pool *pgxpool.Pool) {
	if !telemetry.Logs.Enabled() || !usedWithin(awakeFor) {
		return
	}
	ctx, cancel := context.WithTimeout(context.WithoutCancel(ctx), statsTimeout)
	defer cancel()
	err := saveStats(ctx, pool.Config().ConnConfig, telemetry.Log())
	if err != nil {
		telemetry.Log().WarnContext(ctx, "couldn't save the database stats", telemetry.Err(err))
	}
}

func saveStats(ctx context.Context, app *pgx.ConnConfig, log *slog.Logger) error {
	cfg := app.Copy()
	cfg.Database = statsDB
	cfg.Tracer = nil
	conn, err := pgx.ConnectConfig(ctx, cfg)
	if err != nil {
		return fmt.Errorf("connect to %s: %w", statsDB, err)
	}
	defer func() { _ = conn.Close(context.WithoutCancel(ctx)) }()

	var available bool
	err = conn.QueryRow(ctx, `SELECT count(*) = 2 FROM pg_extension WHERE extname IN ('pg_stat_statements', 'neon')`).Scan(&available)
	if err != nil {
		return fmt.Errorf("look for the statistics: %w", err)
	}
	if !available {
		return nil
	}
	err = logQueries(ctx, conn, app.Database, log)
	if err != nil {
		return fmt.Errorf("query stats: %w", err)
	}
	err = logTotals(ctx, conn, app.Database, log)
	if err != nil {
		return fmt.Errorf("totals: %w", err)
	}
	return nil
}

// logQueries logs the queries that took the most time. Only the statements
// whose values Postgres replaces with $1: it keeps others as written, like
// ALTER ROLE with its password.
func logQueries(ctx context.Context, conn *pgx.Conn, db string, log *slog.Logger) error {
	rows, err := conn.Query(ctx, `
		SELECT s.queryid::text, left(s.query, 2000), s.calls, s.rows, s.total_exec_time, s.max_exec_time,
			s.shared_blks_hit, s.shared_blks_read, s.shared_blk_read_time, s.stats_since
		FROM pg_stat_statements s
		JOIN pg_database d ON d.oid = s.dbid
		WHERE d.datname = $1
		AND s.queryid IS NOT NULL
		AND s.query ~* '^\s*(select|insert|update|delete|merge|with)\s'
		ORDER BY s.total_exec_time DESC
		LIMIT $2`, db, maxStatsQueries)
	if err != nil {
		return err
	}
	defer rows.Close()
	for rows.Next() {
		var (
			id, query                   string
			calls, returned, hits, read int64
			total, slowest, readTime    float64
			since                       time.Time
		)
		err = rows.Scan(&id, &query, &calls, &returned, &total, &slowest, &hits, &read, &readTime, &since)
		if err != nil {
			return err
		}
		log.InfoContext(ctx, "database query stats",
			slog.String("query_id", id),
			slog.String("query_name", seenQueries.of(query)),
			slog.String("query", query),
			slog.Int64("calls", calls),
			slog.Int64("rows", returned),
			slog.Float64("total_ms", total),
			slog.Float64("max_ms", slowest),
			slog.Int64("blocks_hit", hits),
			slog.Int64("blocks_read", read),
			slog.Float64("read_ms", readTime),
			slog.String("since", since.UTC().Format(time.RFC3339Nano)),
		)
	}
	return rows.Err()
}

func logTotals(ctx context.Context, conn *pgx.Conn, db string, log *slog.Logger) error {
	var (
		storageReads, cacheHits, writes float64
		storageSeconds, writeSeconds    float64
		size                            int64
		since                           time.Time
	)
	err := conn.QueryRow(ctx, `
		SELECT
			coalesce(sum(value) FILTER (WHERE metric = 'getpage_wait_seconds_count'), 0)::float8,
			coalesce(sum(value) FILTER (WHERE metric = 'getpage_wait_seconds_sum'), 0)::float8,
			coalesce(sum(value) FILTER (WHERE metric = 'file_cache_hits_total'), 0)::float8,
			coalesce(sum(value) FILTER (WHERE metric = 'commit_latency_seconds_count/total'), 0)::float8,
			coalesce(sum(value) FILTER (WHERE metric = 'commit_latency_seconds_sum/total'), 0)::float8,
			pg_database_size($1::name),
			pg_postmaster_start_time()
		FROM neon.neon_perf_counters`, db).
		Scan(&storageReads, &storageSeconds, &cacheHits, &writes, &writeSeconds, &size, &since)
	if err != nil {
		return err
	}
	log.InfoContext(ctx, "database stats",
		slog.Float64("storage_reads", storageReads),
		slog.Float64("storage_read_ms", storageSeconds*1000),
		slog.Float64("cache_hits", cacheHits),
		slog.Float64("commits", writes),
		slog.Float64("commit_ms", writeSeconds*1000),
		slog.Int64("size_bytes", size),
		slog.String("since", since.UTC().Format(time.RFC3339Nano)),
	)
	return nil
}
