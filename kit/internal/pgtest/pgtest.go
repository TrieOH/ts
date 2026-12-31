// Package pgtest gives the kit's own tests an empty Postgres.
package pgtest

import (
	"context"
	"errors"
	"net"
	"os"
	"testing"
	"time"

	"github.com/MintzyG/boxd"
	"github.com/jackc/pgx/v5/pgxpool"
)

// Start runs a Postgres of the test's own, removed when the test ends. Without
// Docker the test is skipped, except in CI, where it fails.
func Start(t *testing.T) *pgxpool.Pool {
	t.Helper()
	if testing.Short() {
		t.Skip("pgtest: skipped by -short")
	}
	c, err := boxd.Start(t.Context(),
		boxd.WithImage("postgres:19-alpine"),
		boxd.WithPort("5432"),
		boxd.WithEnv("POSTGRES_PASSWORD", "postgres"),
		boxd.WithTmpfs("/var/lib/postgresql"),
		boxd.WithCmd("-c", "fsync=off"),
	)
	if errors.Is(err, boxd.ErrNoDocker) && os.Getenv("CI") == "" {
		t.Skip(err)
	}
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = c.Remove(context.Background()) })

	addr := net.JoinHostPort(c.Host, c.Port("5432"))
	pool, err := pgxpool.New(t.Context(), "postgres://postgres:postgres@"+addr+"/postgres?sslmode=disable")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(pool.Close)

	// The port opens before Postgres answers.
	ctx, cancel := context.WithTimeout(t.Context(), 30*time.Second)
	defer cancel()
	for {
		err = pool.Ping(ctx)
		if err == nil {
			return pool
		}
		if ctx.Err() != nil {
			t.Fatalf("pgtest: Postgres never answered: %v", err)
		}
		time.Sleep(50 * time.Millisecond)
	}
}
