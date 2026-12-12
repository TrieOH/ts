package ports

import (
	"context"

	"Shopd/models"
)

type GadgetRepo interface {
	Get(ctx context.Context, id int64) (*models.Gadget, error)
}
