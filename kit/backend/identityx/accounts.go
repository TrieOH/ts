package identityx

import (
	"context"
	"errors"
	"uuid"

	"github.com/TrieOH/ts/kit/types"

	idx "github.com/TrieOH/TheTree/sdk/go/IdentityX"
)

// ErrNoAccount is what Accounts answers for an account that isn't there.
var ErrNoAccount = errors.New("identityx: no such account")

// Accounts finds people's IdentityX accounts, by email or ID.
type Accounts interface {
	GetByEmail(ctx context.Context, email string) (*idx.Actor, error)
	GetByID(ctx context.Context, id uuid.UUID) (*idx.Actor, error)
}

type accounts struct{ actors *idx.ActorService }

// NewAccounts asks IdentityX, through d.IDX.Client.Actors.
func NewAccounts(actors *idx.ActorService) Accounts { //nolint:ireturn // tests have their own
	return accounts{actors}
}

func (a accounts) GetByEmail(ctx context.Context, email string) (*idx.Actor, error) {
	return named(a.actors.GetByEmail(ctx, email))
}

func (a accounts) GetByID(ctx context.Context, id uuid.UUID) (*idx.Actor, error) {
	return named(a.actors.GetByID(ctx, id))
}

func named(actor *idx.Actor, err error) (*idx.Actor, error) {
	if idx.IsNotFound(err) {
		return nil, ErrNoAccount
	}
	if err != nil {
		return nil, err
	}
	return actor, nil
}

// VerifiedEmail is the address an account has proven, "" when it has none.
func VerifiedEmail(actor *idx.Actor) string {
	if actor.Email == nil || actor.VerifiedAt == nil {
		return ""
	}
	return string(types.Email(*actor.Email).Normalize())
}
