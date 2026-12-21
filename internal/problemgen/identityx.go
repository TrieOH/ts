package problemgen

import (
	"bytes"
	"os"
	"path/filepath"
)

// IdentityX is the only auth module in the kit today (ADR-0025), and this
// file is the one place problemgen knows about it: the cases that answer
// the errors of the IdentityX SDK (sdk/identityx) and of the kit's
// identityx module (lib/backend/identityx). %AUTH_SENTINELS% goes into the
// mapper whenever the spec declares a security scheme (including custom
// auth), while %IDX_*% goes in only when the Backend wires identityx.Module.

// identityxReplacements fills the prelude's %AUTH_SENTINELS% and %IDX_*%
// placeholders.
func identityxReplacements(hasSecurity, hasIdentityX bool) []string {
	authSentinels := ""
	if hasSecurity {
		// The kit's own errors for a request without the credentials an
		// operation's security asks for; any auth answers them.
		authSentinels = `
	{httpserver.ErrMissingBearer, Unauthenticated},
	{httpserver.ErrMissingAPIKey, Unauthenticated},
	{httpserver.ErrNoCredentials, Unauthenticated},`
	}
	if !hasIdentityX {
		return []string{
			"%AUTH_SENTINELS%", authSentinels,
			"%IDX_KIT_IMPORT%", "",
			"%IDX_SDK_IMPORT%", "",
			"%IDX_VARS%", "",
			"%IDX_CASES%", "",
			"%IDX_SENTINELS%", "",
		}
	}
	return []string{
		"%AUTH_SENTINELS%", authSentinels,
		"%IDX_KIT_IMPORT%", "\n\tkit \"github.com/TrieOH/ts/kit/backend/identityx\"",
		"%IDX_SDK_IMPORT%", "\n\tidx \"github.com/TrieOH/TheTree/sdk/go/IdentityX\"\n",
		"%IDX_VARS%", `
		invalidToken  *idx.InvalidTokenError
		notYetValid   *idx.TokenNotYetValidError
		invalidIssuer *idx.InvalidIssuerError
		expired       *idx.TokenExpiredError`,
		"%IDX_CASES%", `
	case errors.As(err, &invalidToken):
		return InvalidToken(invalidToken.Error())
	case errors.As(err, &notYetValid):
		return InvalidToken(notYetValid.Error())
	case errors.As(err, &invalidIssuer):
		return InvalidToken(invalidIssuer.Error())
	case errors.As(err, &expired):
		return TokenExpired(expired.Error())`,
		"%IDX_SENTINELS%", `
	{idx.ErrNoIdentity, Unauthenticated},
	{kit.ErrInvalidAPIKey, InvalidAPIKey},
	{kit.ErrAPIKeysNotAccepted, APIKeysNotAccepted},
	{kit.ErrEmailNotVerified, EmailNotVerified},
	{kit.ErrIntrospectionFailed, IdentityUnavailable},`,
	}
}

// usesSecurity reports whether the spec declares a security scheme
// (components.securitySchemes).
func (b *bundler) usesSecurity() bool {
	return hasItems(get(get(b.root, "components"), "securitySchemes"))
}

// usesIdentityX reports whether the Backend wires the kit's identityx module.
// When cmd/*/main.go exists, it checks for identityx.Module( so custom-auth
// backends with securitySchemes do not pull in the identityx kit/SDK. When no
// cmd/*/main.go exists (e.g. spec-only fixtures), it falls back to usesSecurity.
func (b *bundler) usesIdentityX() bool {
	if !b.usesSecurity() {
		return false
	}
	mains, _ := filepath.Glob(filepath.Join(filepath.Dir(b.specPath), "cmd", "*", "main.go"))
	if len(mains) == 0 {
		return true
	}
	for _, m := range mains {
		src, err := os.ReadFile(m) //nolint:gosec // the Backend's own main.go
		if err == nil && bytes.Contains(src, []byte("identityx.Module(")) {
			return true
		}
	}
	return false
}
