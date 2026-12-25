package database

import (
	"cmp"
	"context"
	"errors"
	"fmt"
	"log/slog"
	"regexp"
	"slices"
	"strings"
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
	statsTimeout = 10 * time.Second

	// The bounds on the log lines of one save.
	maxStatsQueries = 50
	maxStatsTables  = 50
	maxStatsWaits   = 15
	maxStatsPlans   = 10

	// maxQueryText is how much of a query's text is logged. A longer one is
	// cut, so it gets no plan.
	maxQueryText = 4000
)

// lastUse is when a pooled connection was last given back, in Unix
// nanoseconds.
var lastUse atomic.Int64

func markUse() { lastUse.Store(time.Now().UnixNano()) }

func usedWithin(d time.Duration) bool {
	last := lastUse.Load()
	return last != 0 && time.Since(time.Unix(0, last)) < d
}

// SaveStats logs what Neon measured, one line for each:
//
//   - "database query stats": the queries that took the most time.
//   - "database query plan": how Postgres would run the slowest of them. It
//     plans them without running them.
//   - "database wait stats": what Postgres waited on.
//   - "database stats": Neon's storage, cache and commit times.
//   - "database table stats": each table's size, use and unused indexes.
//   - "database health": size, deadlocks and rollbacks.
//
// Neon forgets the first four when it suspends, so a Backend calls it once,
// as it stops. It does nothing when logs aren't exported or when Neon may
// already be asleep, so it never wakes it. A database without Neon's
// statistics, like a local one, is skipped.
//
// The numbers are totals since the line's "since", not since the last save:
// two containers stopping in a row report the same calls. The last two have
// no "since": they go on counting when Neon suspends.
func SaveStats(ctx context.Context, pool *pgxpool.Pool) {
	if !telemetry.Logs.Enabled() || !usedWithin(awakeFor) {
		return
	}
	ctx, cancel := context.WithTimeout(context.WithoutCancel(ctx), statsTimeout)
	defer cancel()
	err := saveStats(ctx, pool, telemetry.Log())
	if err != nil {
		telemetry.Log().WarnContext(ctx, "couldn't save the database stats", telemetry.Err(err))
	}
}

func saveStats(ctx context.Context, pool *pgxpool.Pool, log *slog.Logger) error {
	cfg := pool.Config().ConnConfig
	db := cfg.Database
	cfg.Database = statsDB
	cfg.Tracer = nil
	stats, err := pgx.ConnectConfig(ctx, cfg)
	if err != nil {
		return fmt.Errorf("connect to %s: %w", statsDB, err)
	}
	defer func() { _ = stats.Close(context.WithoutCancel(ctx)) }()

	var available bool
	err = stats.QueryRow(ctx, `SELECT count(*) = 2 FROM pg_extension WHERE extname IN ('pg_stat_statements', 'neon')`).Scan(&available)
	if err != nil {
		return fmt.Errorf("look for the statistics: %w", err)
	}
	if !available {
		return nil
	}

	// One part failing doesn't lose the others.
	var errs []error
	queries, err := readQueries(ctx, stats, db)
	if err != nil {
		errs = append(errs, fmt.Errorf("queries: %w", err))
	}
	for _, q := range queries {
		q.log(ctx, log)
	}
	for part, save := range map[string]func(context.Context, *pgx.Conn, string, *slog.Logger) error{
		"waits": logWaits, "totals": logTotals, "health": logHealth,
	} {
		err = save(ctx, stats, db, log)
		if err != nil {
			errs = append(errs, fmt.Errorf("%s: %w", part, err))
		}
	}

	// Tables and plans are only visible from the Backend's own database.
	conn, err := pool.Acquire(ctx)
	if err != nil {
		return errors.Join(append(errs, fmt.Errorf("connect to %s: %w", db, err))...)
	}
	defer conn.Release()
	err = logTables(ctx, conn.Conn(), log)
	if err != nil {
		errs = append(errs, fmt.Errorf("tables: %w", err))
	}
	logPlans(ctx, conn.Conn(), queries, log)
	return errors.Join(errs...)
}

type queryStats struct {
	id, query             string
	whole                 bool // query isn't cut
	calls, rows           int64
	total, mean, slowest  float64
	blocksHit, blocksRead int64
	readTime              float64
	since                 time.Time
}

// readQueries reads the Backend's queries that took the most time, without the
// maintenance ones Neon runs in the same database. Only the statements
// whose values Postgres replaces with $1: it keeps others as written, like
// ALTER ROLE with its password.
func readQueries(ctx context.Context, conn *pgx.Conn, db string) ([]queryStats, error) {
	rows, err := conn.Query(ctx, `
		SELECT s.queryid::text, left(s.query, $3), length(s.query) <= $3, s.calls, s.rows,
			s.total_exec_time, s.mean_exec_time, s.max_exec_time,
			s.shared_blks_hit, s.shared_blks_read, s.shared_blk_read_time, s.stats_since
		FROM pg_stat_statements s
		JOIN pg_database d ON d.oid = s.dbid
		WHERE d.datname = $1
		AND s.userid = (SELECT oid FROM pg_roles WHERE rolname = current_user)
		AND s.queryid IS NOT NULL
		AND s.query ~* '^\s*(select|insert|update|delete|merge|with)\s'
		ORDER BY s.total_exec_time DESC
		LIMIT $2`, db, maxStatsQueries, maxQueryText)
	if err != nil {
		return nil, err
	}
	return pgx.CollectRows(rows, func(row pgx.CollectableRow) (queryStats, error) {
		var q queryStats
		err := row.Scan(&q.id, &q.query, &q.whole, &q.calls, &q.rows, &q.total, &q.mean, &q.slowest,
			&q.blocksHit, &q.blocksRead, &q.readTime, &q.since)
		return q, err
	})
}

func (q queryStats) log(ctx context.Context, log *slog.Logger) {
	log.InfoContext(ctx, "database query stats",
		slog.String("query_id", q.id),
		slog.String("query_name", seenQueries.of(q.query)),
		slog.String("query", q.query),
		slog.Int64("calls", q.calls),
		slog.Int64("rows", q.rows),
		slog.Float64("total_ms", q.total),
		slog.Float64("mean_ms", q.mean),
		slog.Float64("max_ms", q.slowest),
		slog.Int64("blocks_hit", q.blocksHit),
		slog.Int64("blocks_read", q.blocksRead),
		slog.Float64("read_ms", q.readTime),
		since(q.since),
	)
}

func since(t time.Time) slog.Attr {
	return slog.String("since", t.UTC().Format(time.RFC3339Nano))
}

// logPlans logs how Postgres would run the queries with the slowest average.
// EXPLAIN without ANALYZE never runs them. A query it can't plan without its
// values is left out.
func logPlans(ctx context.Context, conn *pgx.Conn, queries []queryStats, log *slog.Logger) {
	queries = slices.DeleteFunc(slices.Clone(queries), func(q queryStats) bool { return !q.whole })
	slices.SortFunc(queries, func(a, b queryStats) int { return cmp.Compare(b.mean, a.mean) })
	for _, q := range queries[:min(len(queries), maxStatsPlans)] {
		// The simple protocol, since $1 must reach EXPLAIN as it is.
		results, err := conn.PgConn().Exec(ctx, "EXPLAIN (GENERIC_PLAN) "+q.query).ReadAll()
		if err != nil || len(results) != 1 {
			continue
		}
		lines := make([]string, len(results[0].Rows))
		for i, row := range results[0].Rows {
			lines[i] = string(row[0])
		}
		plan := strings.Join(lines, "\n")
		log.InfoContext(ctx, "database query plan",
			slog.String("query_id", q.id),
			slog.String("query_name", seenQueries.of(q.query)),
			slog.Float64("mean_ms", q.mean),
			slog.String("full_reads", strings.Join(fullReads(plan), ", ")),
			slog.String("plan", plan),
		)
	}
}

var seqScan = regexp.MustCompile(`Seq Scan on (\S+)`)

// fullReads is the tables a plan reads from start to end. On a small table
// that's fine; on a big one it often means a missing index.
func fullReads(plan string) []string {
	var tables []string
	for _, m := range seqScan.FindAllStringSubmatch(plan, -1) {
		if !slices.Contains(tables, m[1]) {
			tables = append(tables, m[1])
		}
	}
	return tables
}

// logTables logs the biggest tables. An index is unused when no query has
// read it since the counters started; the ones that enforce uniqueness don't
// count.
func logTables(ctx context.Context, conn *pgx.Conn, log *slog.Logger) error {
	rows, err := conn.Query(ctx, `
		SELECT t.schemaname || '.' || t.relname, pg_total_relation_size(t.relid), pg_indexes_size(t.relid),
			t.n_live_tup, t.n_dead_tup, t.seq_scan, t.seq_tup_read, coalesce(t.idx_scan, 0),
			t.n_tup_ins, t.n_tup_upd, t.n_tup_del, coalesce(u.names, ''), coalesce(u.bytes, 0)::bigint
		FROM pg_stat_user_tables t
		LEFT JOIN LATERAL (
			SELECT string_agg(s.indexrelname, ', ' ORDER BY s.indexrelname) AS names,
				sum(pg_relation_size(s.indexrelid)) AS bytes
			FROM pg_stat_user_indexes s
			JOIN pg_index i ON i.indexrelid = s.indexrelid
			WHERE s.relid = t.relid AND s.idx_scan = 0 AND NOT i.indisunique AND NOT i.indisexclusion
		) u ON true
		ORDER BY 2 DESC
		LIMIT $1`, maxStatsTables)
	if err != nil {
		return err
	}
	defer rows.Close()
	for rows.Next() {
		var (
			table, unused                              string
			size, indexes, live, dead                  int64
			fullReads, fullReadRows, indexReads        int64
			inserted, updated, deleted, unusedIdxBytes int64
		)
		err = rows.Scan(&table, &size, &indexes, &live, &dead, &fullReads, &fullReadRows, &indexReads,
			&inserted, &updated, &deleted, &unused, &unusedIdxBytes)
		if err != nil {
			return err
		}
		log.InfoContext(ctx, "database table stats",
			slog.String("table", table),
			slog.Int64("size_bytes", size),
			slog.Int64("index_bytes", indexes),
			slog.Int64("rows", live),
			slog.Int64("dead_rows", dead),
			slog.Int64("full_reads", fullReads),
			slog.Int64("full_read_rows", fullReadRows),
			slog.Int64("index_reads", indexReads),
			slog.Int64("inserted", inserted),
			slog.Int64("updated", updated),
			slog.Int64("deleted", deleted),
			slog.String("unused_indexes", unused),
			slog.Int64("unused_index_bytes", unusedIdxBytes),
		)
	}
	return rows.Err()
}

// logWaits logs what Postgres spent the most time waiting on, over the whole
// server, Neon's own processes included. Left out is waiting for work.
func logWaits(ctx context.Context, conn *pgx.Conn, _ string, log *slog.Logger) error {
	rows, err := conn.Query(ctx, `
		SELECT wait_class_name, wait_event_name, count, time_us / 1000.0::float8, pg_postmaster_start_time()
		FROM neon.neon_get_wait_event_stats()
		WHERE wait_class_name NOT IN ('Activity', 'Client', 'Timeout')
		AND wait_event_name NOT IN ('Extension', 'Neon/LogicalSlots_Monitor')
		AND count > 0
		ORDER BY time_us DESC
		LIMIT $1`, maxStatsWaits)
	if err != nil {
		return err
	}
	defer rows.Close()
	for rows.Next() {
		var (
			class, event string
			count        int64
			ms           float64
			started      time.Time
		)
		err = rows.Scan(&class, &event, &count, &ms, &started)
		if err != nil {
			return err
		}
		log.InfoContext(ctx, "database wait stats",
			slog.String("wait_type", class),
			slog.String("wait_event", event),
			slog.Int64("waits", count),
			slog.Float64("total_ms", ms),
			since(started),
		)
	}
	return rows.Err()
}

func logHealth(ctx context.Context, conn *pgx.Conn, db string, log *slog.Logger) error {
	var size, committed, rolledBack, deadlocks, tempBytes int64
	err := conn.QueryRow(ctx, `
		SELECT pg_database_size(datid), xact_commit, xact_rollback, deadlocks, temp_bytes
		FROM pg_stat_database WHERE datname = $1`, db).
		Scan(&size, &committed, &rolledBack, &deadlocks, &tempBytes)
	if err != nil {
		return err
	}
	log.InfoContext(ctx, "database health",
		slog.Int64("size_bytes", size),
		slog.Int64("committed", committed),
		slog.Int64("rolled_back", rolledBack),
		slog.Int64("deadlocks", deadlocks),
		slog.Int64("temp_bytes", tempBytes),
	)
	return nil
}

func logTotals(ctx context.Context, conn *pgx.Conn, _ string, log *slog.Logger) error {
	var (
		storageReads, cacheHits, commits float64
		storageSeconds, commitSeconds    float64
		started                          time.Time
	)
	err := conn.QueryRow(ctx, `
		SELECT
			coalesce(sum(value) FILTER (WHERE metric = 'getpage_wait_seconds_count'), 0)::float8,
			coalesce(sum(value) FILTER (WHERE metric = 'getpage_wait_seconds_sum'), 0)::float8,
			coalesce(sum(value) FILTER (WHERE metric = 'file_cache_hits_total'), 0)::float8,
			coalesce(sum(value) FILTER (WHERE metric = 'commit_latency_seconds_count/total'), 0)::float8,
			coalesce(sum(value) FILTER (WHERE metric = 'commit_latency_seconds_sum/total'), 0)::float8,
			pg_postmaster_start_time()
		FROM neon.neon_perf_counters`).
		Scan(&storageReads, &storageSeconds, &cacheHits, &commits, &commitSeconds, &started)
	if err != nil {
		return err
	}
	log.InfoContext(ctx, "database stats",
		slog.Float64("storage_reads", storageReads),
		slog.Float64("storage_read_ms", storageSeconds*1000),
		slog.Float64("cache_hits", cacheHits),
		slog.Float64("commits", commits),
		slog.Float64("commit_ms", commitSeconds*1000),
		since(started),
	)
	return nil
}
