// Package postgres is the kit module for a Backend's own Postgres database:
// the pool, the tx runner, and the named errors repos surface on a
// constraint violation. It never migrates: `just migrate <svc>` owns the schema.
package postgres

import (
	"context"

	"github.com/TrieOH/ts/kit/backend"
	libconfig "github.com/TrieOH/ts/kit/config"
	"github.com/TrieOH/ts/kit/database"
)

// Module connects to the database described by cfg and fills Deps.DB and
// Deps.Tx. constraints maps the schema's constraint names to the named error a
// violation surfaces as (ADR-0016); boot warns when the two drift apart
// (database.RegistryDrift).
func Module(cfg libconfig.Postgres, constraints database.ConstraintErrors) backend.Module {
	return backend.Module{
		Name: "postgres",
		Open: func(ctx context.Context, d *backend.Deps) (backend.Close, error) {
			pool, err := database.SetupDB(ctx, libconfig.DBConnectionConfig(cfg), constraints)
			if err != nil {
				return nil, err
			}
			d.DB = pool
			d.Tx = database.NewPGXTxRunner(pool)
			return func(context.Context) error {
				database.CloseDB(pool)
				return nil
			}, nil
		},
	}
}
