// Package gadgets is the gadgets feature. Build wires it.
package gadgets

import (
	"context"

	"Shopd/models"
	"Shopd/ports"
)

type Deps struct {
	Gadgets ports.GadgetRepo
}

type Operations struct{ Deps }

func New(d Deps) *Operations { return &Operations{Deps: d} }

func (o *Operations) GetGadget(ctx context.Context, gadgetID int64) (*models.Gadget, error) {
	return o.Gadgets.Get(ctx, gadgetID)
}
