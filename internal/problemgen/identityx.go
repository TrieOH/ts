package problemgen

// IdentityX is the only auth a Backend can use today (ADR-0025), and this
// file is the one place problemgen knows about it: the cases that answer
// the errors of the IdentityX SDK (sdk/identityx) and of the kit's
// identityx module (lib/backend/identityx). They go into the shared mapper
// only when the spec declares a security scheme, so a Backend without auth
// doesn't import either package.

// identityxReplacements fills the prelude's %IDX_*% placeholders: the
// IdentityX cases when auth is on, nothing when it's off.
func identityxReplacements(auth bool) []string {
	if !auth {
		return []string{
			"%IDX_KIT_IMPORT%", "",
			"%IDX_SDK_IMPORT%", "",
			"%IDX_VARS%", "",
			"%IDX_CASES%", "",
			"%IDX_SENTINELS%", "",
		}
	}
	return []string{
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

// usesAuth reports whether the spec declares a security scheme
// (components.securitySchemes), which is how a Backend turns auth on.
func (b *bundler) usesAuth() bool {
	return hasItems(get(get(b.root, "components"), "securitySchemes"))
}
