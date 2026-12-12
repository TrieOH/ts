// Package testdb gives integration tests a disposable, migrated Postgres.
//
//	pool := testdb.Postgres(t, "../../../../db/migrations")
//
// One container per test binary: the first call in a package starts a
// Postgres container and applies the goose migrations at mPath exactly
// once; every later call in the same binary reuses the same pool. After
// each test the schema's tables are truncated (RESTART IDENTITY CASCADE),
// so tests share the container without seeing each other's rows.
//
// Two backends:
//
//   - Shared server: when TEST_DATABASE_URL is set (tools/test-db.sh prints
//     it; `just test-all` and CI set it), each test binary creates its own
//     database on that server and migrates it. One server for the whole run,
//     no container start per binary, and parallel packages still never
//     truncate each other's rows. Databases left by finished runs are dropped
//     by the next run.
//   - testcontainers (fallback, plain `go test`): one container per test
//     binary, removed by the testcontainers reaper (Ryuk) when the process
//     exits.
package testdb

import (
	"context"
	"errors"
	"fmt"
	"net"
	"os"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"syscall"
	"testing"
	"time"

	"github.com/TrieOH/ts/kit/database"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"
	_ "github.com/jackc/pgx/v5/stdlib" // register the "pgx" database/sql driver for wait.ForSQL
	"github.com/moby/moby/api/types/network"
	"github.com/testcontainers/testcontainers-go"
	"github.com/testcontainers/testcontainers-go/modules/postgres"
	"github.com/testcontainers/testcontainers-go/wait"
)

// Postgres returns a pool connected to the package's shared disposable
// Postgres. The container is started and the migrations at mPath applied
// once per test binary (first call wins); subsequent calls return the same
// pool. A truncate-all runs after each test (and its subtests), so the
// next test starts from a clean schema without paying for a container +
// migrations again.
//
// Pass an empty mPath to skip migrations (e.g. when the test manages its
// own schema).
//
// Tests share the pool, so they must leave no transactions open at the end
// of the test body (pgxpool rolls aborted transactions back on release,
// and the truncate in t.Cleanup would otherwise block on their locks).
//
// Without TEST_DATABASE_URL and with no Docker daemon reachable, the test is
// SKIPPED rather than failed (testcontainers.SkipIfProviderIsNotHealthy).
func Postgres(tb testing.TB, mPath string) *pgxpool.Pool {
	tb.Helper()

	if t, ok := tb.(*testing.T); ok {
		// -short mode: skip all testcontainers-backed tests. This is how the
		// deploy pipeline splits "unit" (R2, fast, no docker needed) from
		// "integration" (R6, testcontainers on the runner) — see
		// .github/workflows/deploy.yml.
		if testing.Short() {
			t.Skip("testdb: -short mode: skipping database-backed test")
		}
		if sharedURL() == "" {
			testcontainers.SkipIfProviderIsNotHealthy(t)
		}
	}

	ent := entryFor(mPath)
	ent.once.Do(func() {
		if url := sharedURL(); url != "" {
			ent.pool, ent.err = startShared(url, mPath)
		} else {
			ent.pool, ent.err = start(mPath)
		}
	})
	if ent.err != nil {
		tb.Fatalf("testdb: start postgres: %v", ent.err)
	}

	tb.Cleanup(func() {
		err := truncateAll(ent.pool)
		if err != nil {
			tb.Errorf("testdb: reset schema after test: %v", err)
		}
	})

	return ent.pool
}

type entry struct {
	once sync.Once
	pool *pgxpool.Pool
	err  error
}

var (
	mu      sync.Mutex
	entries = map[string]*entry{}
)

// entryFor returns the per-migration-path singleton. Keying by mPath keeps
// callers with different schema needs (migrated vs raw) in the same binary
// on separate containers instead of silently sharing the wrong schema.
func entryFor(mPath string) *entry {
	mu.Lock()
	defer mu.Unlock()
	e, ok := entries[mPath]
	if !ok {
		e = &entry{}
		entries[mPath] = e
	}
	return e
}

func sharedURL() string { return os.Getenv("TEST_DATABASE_URL") }

// dbPrefix names the databases this package creates on the shared server:
// testdb_<pid>_<n>. The pid lets a later run tell a finished run's leftovers
// from a live binary's database.
const dbPrefix = "testdb_"

var dbSeq atomic.Int64

// startShared creates this binary's own database on the shared server,
// migrates it and returns a pool on it. It first drops the databases of
// test processes that are no longer running, so a warm local server does
// not pile them up.
func startShared(url, mPath string) (*pgxpool.Pool, error) {
	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Minute)
	defer cancel()

	admin, err := pgx.Connect(ctx, url)
	if err != nil {
		return nil, fmt.Errorf("connect to TEST_DATABASE_URL: %w", err)
	}
	defer func() { _ = admin.Close(ctx) }()

	err = dropStale(ctx, admin)
	if err != nil {
		return nil, fmt.Errorf("drop stale databases: %w", err)
	}

	name := fmt.Sprintf("%s%d_%d", dbPrefix, os.Getpid(), dbSeq.Add(1))
	_, err = admin.Exec(ctx, "CREATE DATABASE "+pgx.Identifier{name}.Sanitize())
	if err != nil {
		return nil, fmt.Errorf("create database %s: %w", name, err)
	}

	cfg, err := pgxpool.ParseConfig(url)
	if err != nil {
		return nil, err
	}
	cfg.ConnConfig.Database = name
	return connectAndMigrate(ctx, cfg, mPath)
}

// dropStale drops the databases left by test processes that have exited.
func dropStale(ctx context.Context, admin *pgx.Conn) error {
	rows, err := admin.Query(ctx, "SELECT datname FROM pg_database WHERE starts_with(datname, $1)", dbPrefix)
	if err != nil {
		return err
	}
	names, err := pgx.CollectRows(rows, pgx.RowTo[string])
	if err != nil {
		return err
	}
	for _, name := range names {
		pidPart, _, ok := strings.Cut(strings.TrimPrefix(name, dbPrefix), "_")
		pid, err := strconv.Atoi(pidPart)
		if !ok || err != nil || processAlive(pid) {
			continue
		}
		_, err = admin.Exec(ctx, "DROP DATABASE IF EXISTS "+pgx.Identifier{name}.Sanitize()+" WITH (FORCE)")
		if err != nil {
			return fmt.Errorf("drop %s: %w", name, err)
		}
	}
	return nil
}

func processAlive(pid int) bool {
	p, err := os.FindProcess(pid)
	if err != nil {
		return false
	}
	err = p.Signal(syscall.Signal(0))
	return err == nil || errors.Is(err, syscall.EPERM)
}

func start(mPath string) (*pgxpool.Pool, error) {
	ctx := context.Background()
	container, err := postgres.Run(ctx, "postgres:18-alpine",
		postgres.WithDatabase("testdb"),
		postgres.WithUsername("testdb"),
		postgres.WithPassword("testdb"),
		testcontainers.WithWaitStrategy(
			// Poll TCP with a real query instead of counting log lines: the
			// docker-entrypoint's temporary initdb server only listens on a
			// unix socket, so the first successful connection is the real
			// server — this returns as soon as the server is usable and
			// avoids the fragile "wait for the second ready log" dance.
			wait.ForSQL("5432/tcp", "pgx", func(host string, port network.Port) string {
				return "postgres://testdb:testdb@" + net.JoinHostPort(host, port.Port()) + "/testdb?sslmode=disable"
			}).WithStartupTimeout(60*time.Second),
		),
	)
	if err != nil {
		return nil, err
	}

	dsn, err := container.ConnectionString(ctx, "sslmode=disable")
	if err != nil {
		return nil, err
	}

	cfg, err := pgxpool.ParseConfig(dsn)
	if err != nil {
		return nil, err
	}
	return connectAndMigrate(ctx, cfg, mPath)
}

// connectAndMigrate opens the pool and applies the migrations at mPath, if any.
func connectAndMigrate(ctx context.Context, cfg *pgxpool.Config, mPath string) (*pgxpool.Pool, error) {
	pool, err := pgxpool.NewWithConfig(ctx, cfg)
	if err != nil {
		return nil, err
	}
	err = pool.Ping(ctx)
	if err != nil {
		pool.Close()
		return nil, err
	}

	if mPath != "" {
		err := database.RunMigrations(pool, mPath)
		if err != nil {
			pool.Close()
			return nil, fmt.Errorf("migrations: %w", err)
		}
	}

	return pool, nil
}

// truncateAll empties every table in the public schema, resetting identity
// sequences and cascading through foreign keys, so the next test starts
// from a clean slate while the schema (migrations, types, extensions)
// stays put.
func truncateAll(pool *pgxpool.Pool) error {
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()

	rows, err := pool.Query(ctx, `SELECT quote_ident(tablename) FROM pg_tables WHERE schemaname = 'public'`)
	if err != nil {
		return err
	}
	var tables []string
	for rows.Next() {
		var name string
		err := rows.Scan(&name)
		if err != nil {
			rows.Close()
			return err
		}
		tables = append(tables, name)
	}
	rows.Close()
	err = rows.Err()
	if err != nil {
		return err
	}
	if len(tables) == 0 {
		return nil
	}
	_, err = pool.Exec(ctx, "TRUNCATE "+strings.Join(tables, ", ")+" RESTART IDENTITY CASCADE")
	return err
}
