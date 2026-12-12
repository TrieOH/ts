// Package app wires Shopd's features.
package app

import (
	"context"

	"Shopd/internal/features/gadgets"
	"Shopd/internal/openapi"
	"Shopd/internal/sqlc"

	"github.com/TrieOH/ts/kit/backend"
	"github.com/TrieOH/ts/kit/httpserver"
	"github.com/go-chi/chi/v5"
)

func Build(_ context.Context, d *backend.Deps, r chi.Router) error {
	q := sqlc.New(d.DB)
	gadgetsRepo := gadgets.NewRepo(q)

	srv := newServer(
		gadgets.NewHandlers(gadgets.New(gadgets.Deps{Gadgets: gadgetsRepo})),
	)

	chains, err := d.Chains(httpserver.Primitives{})
	if err != nil {
		return err
	}
	openapi.Mount(r, srv, chains)
	return nil
}
