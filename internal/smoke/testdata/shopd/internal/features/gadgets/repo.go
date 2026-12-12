package gadgets

import (
	"context"

	"Shopd/errs"
	"Shopd/internal/sqlc"
	"Shopd/models"
	"Shopd/ports"

	"github.com/TrieOH/ts/kit/database"
)

type Repo struct {
	q   *sqlc.Queries
	dbe database.ErrorHandler
}

var _ ports.GadgetRepo = (*Repo)(nil)

func NewRepo(q *sqlc.Queries) *Repo {
	return &Repo{q: q, dbe: database.NewErrorHandler(errs.ErrGadgetNotFound)}
}

func (repo *Repo) Get(ctx context.Context, id int64) (*models.Gadget, error) {
	g, err := database.Queries(ctx, repo.q).GetGadget(ctx, id)
	if err != nil {
		return nil, repo.dbe(err)
	}
	return &models.Gadget{ID: g.ID, Name: g.Name}, nil
}
