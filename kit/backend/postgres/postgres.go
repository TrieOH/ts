// Package postgres is the kit module for a Backend's own Postgres database:
// the pool, the tx runner, and the named errors repos surface on a
// constraint violation. It never migrates: `just migrate <svc>` owns the schema.
package postgres

import (
	"cmp"
	"context"
	"errors"
	"fmt"
	"io/fs"
	"log/slog"
	"path"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/jackc/pgx/v5/pgconn"
	"github.com/jackc/pgx/v5/pgxpool"

	"github.com/TrieOH/ts/kit/backend"
	libconfig "github.com/TrieOH/ts/kit/config"
	"github.com/TrieOH/ts/kit/database"
)

// Option configures Module.
type Option func(*options)

type options struct {
	backend    string
	migrations fs.FS
	skipPing   bool
}

// SkipPing leaves out the ping after connecting, for a Backend whose Build
// starts with a query of its own and retries it (database.Config.SkipPing).
func SkipPing() Option { return func(o *options) { o.skipPing = true } }

// Migrations lets Module warn at boot when the database is behind the
// backend's migrations (db.Migrations, the embedded db/migrations). It never
// runs them.
func Migrations(backend string, migrations fs.FS) Option {
	return func(o *options) { o.backend, o.migrations = backend, migrations }
}

// Module connects to the database described by cfg and fills Deps.DB and
// Deps.Tx. constraints maps the schema's constraint names to the named error a
// violation surfaces as (ADR-0016); boot warns when the two drift apart
// (database.RegistryDrift). With Migrations, boot also warns about the
// migrations the database hasn't applied. Both only warn, so they run
// checkDelay after the connect: a cold start doesn't wait for them.
func Module(cfg libconfig.Postgres, constraints database.ConstraintErrors, opts ...Option) backend.Module {
	var o options
	for _, opt := range opts {
		opt(&o)
	}
	return backend.Module{
		Name: "postgres",
		Open: func(ctx context.Context, d *backend.Deps) (backend.Close, error) {
			conn := libconfig.DBConnectionConfig(cfg)
			conn.SkipPing = o.skipPing
			pool, err := database.Connect(ctx, conn, constraints)
			if err != nil {
				return nil, err
			}
			stopCheck := afterBoot(ctx, func(ctx context.Context) {
				database.CheckConstraints(ctx, pool, constraints)
				if o.migrations != nil {
					warnPending(ctx, pool, o)
				}
			})
			d.DB = pool
			d.Tx = database.NewPGXTxRunner(pool)
			return func(context.Context) error {
				stopCheck()
				database.CloseDB(pool)
				return nil
			}, nil
		},
	}
}

// checkDelay leaves the first requests the connection the boot opened.
const checkDelay = 5 * time.Second

// afterBoot runs check once, checkDelay from now. The returned stop cancels it
// and waits for it to end, so the pool can close.
func afterBoot(ctx context.Context, check func(context.Context)) (stop func()) {
	ctx, cancel := context.WithCancel(context.WithoutCancel(ctx))
	done := make(chan struct{})
	go func() {
		defer close(done)
		select {
		case <-time.After(checkDelay):
			check(ctx)
		case <-ctx.Done():
		}
	}()
	return func() {
		cancel()
		<-done
	}
}

// warnPending logs one readable warning listing the migrations the
// database is behind on. Failing to tell isn't an error: it only warns.
func warnPending(ctx context.Context, pool *pgxpool.Pool, o options) {
	var applied int64
	err := pool.QueryRow(ctx, "SELECT coalesce(max(version_id), 0) FROM goose_db_version WHERE is_applied").Scan(&applied)
	pgErr, ok := errors.AsType[*pgconn.PgError](err)
	if ok && pgErr.Code == "42P01" {
		applied, err = 0, nil // never migrated: no goose table yet
	}
	if ctx.Err() != nil {
		return // the process is stopping
	}
	if err != nil {
		slog.WarnContext(ctx, "couldn't tell whether migrations are pending", "err", err)
		return
	}
	pending, err := Pending(o.migrations, applied)
	if err != nil || len(pending) == 0 {
		return
	}
	slog.WarnContext(ctx, fmt.Sprintf("%d pending migrations (%s): run just migrate %s", len(pending), strings.Join(pending, ", "), o.backend))
}

// Pending is the migrations in fsys (NNN_name.sql, goose's numbering) newer
// than version applied, by name without .sql, oldest first.
func Pending(fsys fs.FS, applied int64) ([]string, error) {
	files, err := fs.Glob(fsys, "*.sql")
	if err != nil {
		return nil, err
	}
	if len(files) == 0 {
		files, err = fs.Glob(fsys, "*/*.sql")
		if err != nil {
			return nil, err
		}
	}
	type mig struct {
		v    int64
		name string
	}
	var out []mig
	for _, f := range files {
		base := path.Base(f)
		num, _, ok := strings.Cut(base, "_")
		v, err := strconv.ParseInt(num, 10, 64)
		if !ok || err != nil || v <= applied {
			continue
		}
		out = append(out, mig{v, strings.TrimSuffix(base, ".sql")})
	}
	slices.SortFunc(out, func(a, b mig) int { return cmp.Compare(a.v, b.v) })
	names := make([]string, len(out))
	for i, m := range out {
		names[i] = m.name
	}
	return names, nil
}
