package testdb

import (
	"context"
	"net"
	"testing"

	"github.com/jackc/pgx/v5/pgxpool"
)

// Broken is a pool whose every query fails with err, for tests of what
// happens when the database is down, or of code that mustn't reach it. It
// needs no Postgres, so it runs in -short mode too.
func Broken(tb testing.TB, err error) *pgxpool.Pool {
	tb.Helper()
	cfg, cfgErr := pgxpool.ParseConfig("postgres://localhost/broken?sslmode=disable")
	if cfgErr != nil {
		tb.Fatalf("testdb: %v", cfgErr)
	}
	cfg.ConnConfig.DialFunc = func(context.Context, string, string) (net.Conn, error) { return nil, err }
	cfg.ConnConfig.LookupFunc = func(context.Context, string) ([]string, error) { return []string{"127.0.0.1"}, nil }
	pool, cfgErr := pgxpool.NewWithConfig(context.Background(), cfg)
	if cfgErr != nil {
		tb.Fatalf("testdb: %v", cfgErr)
	}
	tb.Cleanup(pool.Close)
	return pool
}
