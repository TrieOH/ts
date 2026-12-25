// Package identityx is the kit module for Backends that consume IdentityX:
// the SDK client, and the one implementation of the auth primitives every
// consumer authenticates requests with (JWT, API key, either). It replaces
// the per-Backend auth.go copies, which had drifted — Payssage's hardcoded
// the API-key introspect host.
//
// IdentityX itself issues the tokens, so it does not list this module: it
// builds its own primitives and passes them to Deps.Chains.
package identityx

import (
	"context"
	"crypto/subtle"
	"errors"
	"fmt"
	"net/http"
	"time"
	"uuid"

	"github.com/TrieOH/ts/kit/backend"
	"github.com/TrieOH/ts/kit/httpserver"
	"github.com/TrieOH/ts/kit/telemetry"

	idx "github.com/TrieOH/TheTree/sdk/go/IdentityX"
)

// introspectTimeout bounds one API-key introspection call.
const introspectTimeout = 15 * time.Second

// The authenticators' rejections. Every Backend's generated problems
// answer them (ADR-0019): the auth middleware writes them through the
// Backend's mapper like any other error.
var (
	ErrEmailNotVerified   = errors.New("verified email required")
	ErrAPIKeysNotAccepted = errors.New("this service doesn't accept API keys; send a bearer token from IdentityX instead")
	ErrInvalidAPIKey      = errors.New("IdentityX doesn't recognize this API key: it is unknown, revoked or malformed; check the key, or create a new one")
	// ErrIntrospectionFailed is an API key IdentityX could not be asked
	// about (unreachable, or an unreadable answer); the cause is wrapped
	// for the logs.
	ErrIntrospectionFailed = errors.New("IdentityX couldn't be reached to check the API key; retry in a moment")
)

// Config is the IdentityX client block, read from the environment
// unprefixed (IDENTITY_X_URL, _API_KEY, _PROJECT_ID, ...). A Backend that
// lists the module puts it in its config struct.
type Config struct {
	URL       string    `env:"IDENTITY_X_URL,required"`
	APIKey    string    `env:"IDENTITY_X_API_KEY,required"`
	ProjectID uuid.UUID `env:"IDENTITY_X_PROJECT_ID,required"`
	// Issuer is the iss IdentityX signs with; empty means the SDK default.
	Issuer string `env:"IDENTITY_X_ISSUER"`
	// Domain pins the project's verified domain in tokens; empty skips it.
	Domain string `env:"IDENTITY_X_DOMAIN"`
}

// sdk is the SDK client config for c.
func (c Config) sdk(debug bool) idx.Config {
	return idx.Config{
		BaseURL:   c.URL,
		APIKey:    c.APIKey,
		ProjectID: c.ProjectID,
		Issuer:    c.Issuer,
		Domain:    c.Domain,
		Debug:     debug,
	}
}

// Option tunes the module per Backend.
type Option func(*options)

type options struct {
	debug                bool
	requireVerifiedEmail bool
	acceptAPIKeys        bool
}

// Debug turns on the SDK client's request logging: every request and
// response, bodies included, goes to stdout. Off by default and never set
// by a deployed Backend, since IdentityX bodies carry profiles and emails;
// it's for troubleshooting locally.
func Debug(on bool) Option {
	return func(o *options) { o.debug = on }
}

// RequireVerifiedEmail rejects JWT-authenticated callers whose email is not
// verified (401, ErrEmailNotVerified). Public routes are unaffected.
func RequireVerifiedEmail(on bool) Option {
	return func(o *options) { o.requireVerifiedEmail = on }
}

// AcceptAPIKeys authenticates X-API-KEY callers by introspecting the key
// against IdentityX (at the configured IDENTITY_X_URL). Without it, an API
// key is refused (401, ErrAPIKeysNotAccepted): the Backend has no public API.
func AcceptAPIKeys() Option {
	return func(o *options) { o.acceptAPIKeys = true }
}

// Module builds the IdentityX SDK client and fills Deps.IDX with it and the
// auth primitives. It makes no call at boot: the JWKS is fetched on the first
// token to verify. A boot-time fetch woke IdentityX on every cold start of a
// consumer, and failed the boot whenever IdentityX was slower to start than
// the fetch's timeout.
func Module(cfg Config, opts ...Option) backend.Module {
	var o options
	for _, opt := range opts {
		opt(&o)
	}
	return backend.Module{
		Name: "identityx",
		Open: func(_ context.Context, d *backend.Deps) (backend.Close, error) {
			client, err := idx.NewClient(cfg.sdk(o.debug))
			if err != nil {
				return nil, err
			}
			d.IDX = &backend.IdentityX{
				Client: client,
				Auth:   primitives(client, o),
			}
			d.KeyProject = ownKey(cfg)
			return backend.NoClose, nil
		},
	}
}

// ownKey accepts only the Backend's own API key, which its website's server
// sends too. Comparing takes no call to IdentityX, so rate limiting never
// wakes it.
func ownKey(cfg Config) httpserver.KeyProject {
	return func(_ context.Context, rawKey string) (string, bool) {
		ok := cfg.APIKey != "" && subtle.ConstantTimeCompare([]byte(rawKey), []byte(cfg.APIKey)) == 1
		return cfg.ProjectID.String(), ok
	}
}

// primitives builds the JWT / API key / either middlewares.
func primitives(client *idx.Client, o options) httpserver.Primitives {
	return httpserver.Authenticators{
		JWT:    jwtAuth(client, o.requireVerifiedEmail),
		APIKey: apiKeyAuth(client, o.acceptAPIKeys),
	}.Primitives()
}

// jwtAuth verifies the token and writes its subject into the context as
// the caller's identity.
func jwtAuth(client *idx.Client, requireVerified bool) func(context.Context, string) (context.Context, error) {
	return func(ctx context.Context, token string) (context.Context, error) {
		claims, err := client.Tokens.VerifyAccessToken(ctx, token)
		if err != nil {
			return ctx, err
		}
		if requireVerified && claims.Sub.VerifiedAt == nil {
			return ctx, ErrEmailNotVerified
		}
		return withCaller(ctx, idx.IdentityFromClaims(claims)), nil
	}
}

// apiKeyAuth refuses API keys, or introspects them when the Backend opted
// in with AcceptAPIKeys.
func apiKeyAuth(client *idx.Client, accept bool) func(context.Context, string) (context.Context, error) {
	if !accept {
		return func(ctx context.Context, _ string) (context.Context, error) {
			return ctx, ErrAPIKeysNotAccepted
		}
	}
	return func(ctx context.Context, rawKey string) (context.Context, error) {
		ident, err := introspect(ctx, client, rawKey)
		if err != nil {
			return ctx, err
		}
		return withCaller(ctx, ident), nil
	}
}

// withCaller puts the caller's identity in ctx and records it on the
// operation span.
func withCaller(ctx context.Context, ident *idx.Identity) context.Context {
	project := ""
	if ident.Sub.ProjectID != nil {
		project = ident.Sub.ProjectID.String()
	}
	telemetry.Caller(ctx, ident.Sub.ID.String(), project, string(ident.Cred.Type))
	return idx.WithIdentity(ctx, ident)
}

// introspect asks IdentityX who owns rawKey. Only 401 and 403 mean IdentityX
// rejected the key (ErrInvalidAPIKey); any other failure (5xx, 429, a
// cold-start timeout, an unreadable answer) is ErrIntrospectionFailed, so an
// outage never tells a caller with a valid key that it was revoked.
func introspect(ctx context.Context, client *idx.Client, rawKey string) (*idx.Identity, error) {
	ctx, cancel := context.WithTimeout(ctx, introspectTimeout)
	defer cancel()
	ident, err := client.Tokens.IntrospectAPIKey(ctx, rawKey)
	switch {
	case idx.IsUnauthorized(err), idx.IsForbidden(err):
		return nil, ErrInvalidAPIKey
	case err != nil:
		return nil, fmt.Errorf("%w: %w", ErrIntrospectionFailed, err)
	}
	return ident, nil
}

// LegalGuard refuses, with refusal, people who missed the deadline to accept
// the project's terms or privacy policy (IdentityX's ADR-0031). It leaves the
// except operations alone: whoever doesn't accept must still be able to take
// their data and close their account. API keys and public routes pass.
//
// Someone who accepts has to refresh their session to get through. It doesn't
// ask IdentityX, so it refuses people even while IdentityX's own enforcement
// is off: add it behind a setting.
func LegalGuard(refusal error, except ...string) httpserver.Guard {
	return httpserver.Guard{
		Name:   "legal guard",
		Except: except,
		With: func(next http.Handler) http.Handler {
			return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				ident, err := idx.RequireIdentity(r.Context())
				if err == nil && ident.LegalAcceptanceOverdue(time.Now()) {
					httpserver.WriteError(w, r, refusal)
					return
				}
				next.ServeHTTP(w, r)
			})
		},
	}
}
