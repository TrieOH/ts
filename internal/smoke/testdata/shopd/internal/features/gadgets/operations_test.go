package gadgets

import (
	"context"
	"testing"

	"Shopd/models"
)

type fakeRepo struct{}

func (fakeRepo) Get(_ context.Context, id int64) (*models.Gadget, error) {
	return &models.Gadget{ID: id, Name: "spinner"}, nil
}

func TestGetGadget(t *testing.T) {
	g, err := New(Deps{Gadgets: fakeRepo{}}).GetGadget(t.Context(), 7)
	if err != nil || g.ID != 7 {
		t.Fatalf("got %v, %v", g, err)
	}
}
