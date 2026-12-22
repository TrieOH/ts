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
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"strings"
	"time"
	"uuid"

	"github.com/TrieOH/ts/kit/backend"
	"github.com/TrieOH/ts/kit/httpserver"
	"github.com/TrieOH/ts/kit/telemetry"

	idx "github.com/TrieOH/TheTree/sdk/go/IdentityX"
)

// introspectTimeout bounds one API-key introspection call.
const introspectTimeout = 15 * time.Second

// maxDrain bounds how much of an unread introspection body is discarded to
// keep the connection reusable.
const maxDrain = 64 << 10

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
	httpClient           *http.Client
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

// HTTPClient overrides the client used for introspection. Tests only.
func HTTPClient(c *http.Client) Option {
	return func(o *options) { o.httpClient = c }
}

// Module builds the IdentityX SDK client and fills Deps.IDX with it and the
// auth primitives. It makes no call at boot: the JWKS is fetched on the first
// token to verify. A boot-time fetch woke IdentityX on every cold start of a
// consumer, and failed the boot whenever IdentityX was slower to start than
// the fetch's timeout.
func Module(cfg Config, opts ...Option) backend.Module {
	o := options{httpClient: &http.Client{Timeout: introspectTimeout}}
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
				Auth:   primitives(client, cfg.URL, o),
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
func primitives(client *idx.Client, baseURL string, o options) httpserver.Primitives {
	return httpserver.Authenticators{
		JWT:    jwtAuth(client, o.requireVerifiedEmail),
		APIKey: apiKeyAuth(baseURL, o),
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
		return withCaller(ctx, &idx.Identity{
			Sub:  idx.SubjectFromAccessSub(claims.Sub),
			Cred: idx.Credential{Type: "token"},
		}), nil
	}
}

// apiKeyAuth refuses API keys, or introspects them when the Backend opted
// in with AcceptAPIKeys.
func apiKeyAuth(baseURL string, o options) func(context.Context, string) (context.Context, error) {
	if !o.acceptAPIKeys {
		return func(ctx context.Context, _ string) (context.Context, error) {
			return ctx, ErrAPIKeysNotAccepted
		}
	}
	introspectURL := strings.TrimSuffix(baseURL, "/") + "/auth/introspect"
	return func(ctx context.Context, rawKey string) (context.Context, error) {
		ident, err := introspect(ctx, o.httpClient, introspectURL, rawKey)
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

// introspect asks IdentityX who owns rawKey. IdentityX answers with the
// identity. Only 401 and 403 mean IdentityX rejected the key
// (ErrInvalidAPIKey); any other non-2xx (5xx, 429, a cold-start timeout),
// a transport failure or an unreadable answer is ErrIntrospectionFailed, so
// an outage never tells a caller with a valid key that it was revoked.
func introspect(ctx context.Context, client *http.Client, url, rawKey string) (*idx.Identity, error) {
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, url, nil)
	if err != nil {
		return nil, fmt.Errorf("%w: build request: %w", ErrIntrospectionFailed, err)
	}
	req.Header.Set("X-API-KEY", rawKey)
	resp, err := client.Do(req)
	if err != nil {
		return nil, fmt.Errorf("%w: %w", ErrIntrospectionFailed, err)
	}
	defer func() {
		// Drain what's left so the keep-alive connection is reused.
		_, _ = io.Copy(io.Discard, io.LimitReader(resp.Body, maxDrain))
		_ = resp.Body.Close()
	}()
	switch {
	case resp.StatusCode == http.StatusUnauthorized, resp.StatusCode == http.StatusForbidden:
		return nil, ErrInvalidAPIKey
	case resp.StatusCode/100 != 2:
		return nil, fmt.Errorf("%w: IdentityX answered %d", ErrIntrospectionFailed, resp.StatusCode)
	}
	body, err := io.ReadAll(resp.Body)
	if err != nil {
		return nil, fmt.Errorf("%w: read: %w", ErrIntrospectionFailed, err)
	}
	var identity idx.Identity
	err = json.Unmarshal(body, &identity)
	if err != nil {
		return nil, fmt.Errorf("%w: decode: %w", ErrIntrospectionFailed, err)
	}
	return &identity, nil
}
