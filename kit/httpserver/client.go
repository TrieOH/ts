package httpserver

import (
	"context"
	"crypto/sha256"
	"net/http"
	"net/netip"
	"strings"
	"sync"
	"time"
	"unicode"
)

// clientIPKeyHeader carries an IdentityX project's API key next to
// X-Client-IP. It is not X-API-Key on purpose: this header never
// authenticates the caller, so it can ride along with a user's own token.
const clientIPKeyHeader = "X-Client-IP-Key"

// KeyProject answers which IdentityX project an API key belongs to, false
// when the key isn't valid.
type KeyProject func(ctx context.Context, rawKey string) (project string, ok bool)

// Client is who a request counts as in a rate limit.
type Client struct {
	// Peer is the address that made the call.
	Peer string
	// Project and IP are set when a customer's server made the call with its
	// project's API key: the project, and the user's IP as that server told
	// it. Nothing proves the IP, so it only counts within Project.
	Project string
	IP      string
	// UserAgent is what the caller says it is, cleaned to be stored, or "". It's
	// a hint and never proof.
	UserAgent string
}

// workerEgress is the address Cloudflare puts in CF-Connecting-IP when a
// Worker of another zone makes the request. It's a front calling for its
// user without its API key, so the user's address is unknown.
//
// https://developers.cloudflare.com/fundamentals/reference/http-headers/#cf-connecting-ip-in-worker-subrequests
var workerEgress = netip.MustParseAddr("2a06:98c0:3600::103")

// Address is this client's IP in what belongs to project, to store: the user's
// when project's own server told it, else the address that made the call, as
// Key counts it. It's "" when nobody knows it.
func (c Client) Address(project string) string {
	raw := c.Peer
	if c.Project != "" && c.Project == project {
		raw = c.IP
	}
	ip, err := netip.ParseAddr(raw)
	if err != nil {
		ap, err := netip.ParseAddrPort(raw)
		if err != nil {
			return ""
		}
		ip = ap.Addr()
	}
	ip = ip.Unmap()
	if ip == workerEgress {
		return ""
	}
	return ip.String()
}

// maxUserAgent bounds what is kept of a user agent, in runes.
const maxUserAgent = 512

func userAgent(raw string) string {
	clean := []rune(strings.Map(func(r rune) rune {
		if unicode.IsControl(r) {
			return -1
		}
		return r
	}, strings.ToValidUTF8(raw, "")))
	return string(clean[:min(len(clean), maxUserAgent)])
}

type clientKey struct{}

// ClientFrom is the client of the request behind ctx.
func ClientFrom(ctx context.Context) Client {
	c, _ := ctx.Value(clientKey{}).(Client)
	return c
}

// WithClient sets the client of ctx. The router does it for every request.
func WithClient(ctx context.Context, c Client) context.Context {
	return context.WithValue(ctx, clientKey{}, c)
}

// Key is what to count this client by in a limit that belongs to project:
// the user's IP when project's own server told it, else the address that
// made the call. A server can't choose what it counts as anywhere else.
func (c Client) Key(project string) string {
	if c.Project == "" || c.Project != project {
		return limiterKey(c.Peer)
	}
	return c.Project + "|" + limiterKey(c.IP)
}

// ipClaim is an X-Client-IP and the key sent with it, not yet checked.
type ipClaim struct{ ip, key string }

type ipClaimKey struct{}

// keyProjectTTL is how long a valid key's project is remembered, and so how
// long a revoked key can still name IPs.
const keyProjectTTL = time.Minute

type knownKey struct {
	project string
	until   time.Time
}

// clientLimits resolves each request's Client and holds it to the limits.
type clientLimits struct {
	keyProject KeyProject
	// perClient and perProject are nil when rate limiting is off.
	perClient  *rateLimiter
	perProject *rateLimiter
	now        func() time.Time

	mu sync.Mutex
	// known has only valid keys, so guessing keys can't grow it.
	known map[[sha256.Size]byte]knownKey
}

func newClientLimits(rl RateLimit, keyProject KeyProject) *clientLimits {
	l := &clientLimits{keyProject: keyProject, now: time.Now, known: map[[sha256.Size]byte]knownKey{}}
	if !rl.Disabled {
		l.perClient = newRateLimiter(rl)
		l.perProject = newRateLimiter(RateLimit{RPS: rl.ProjectRPS, Burst: rl.ProjectBurst})
	}
	return l
}

func (l *clientLimits) middleware(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		client, ok := l.admit(r)
		if !ok {
			WriteError(w, r, ErrRateLimited)
			return
		}
		next.ServeHTTP(w, r.WithContext(WithClient(r.Context(), client)))
	})
}

// admit works out the request's client and takes it off the limits. A
// request with a project's key counts for its user and for the project, any
// other for the address that made it. So does looking up a key not seen
// lately, or anyone could send made-up keys and have each one looked up.
func (l *clientLimits) admit(r *http.Request) (Client, bool) {
	client := Client{Peer: r.RemoteAddr, UserAgent: userAgent(r.UserAgent())}
	peer := limiterKey(client.Peer)

	claim, claimed := r.Context().Value(ipClaimKey{}).(ipClaim)
	if !claimed || l.keyProject == nil {
		return client, allow(l.perClient, peer)
	}
	hash := sha256.Sum256([]byte(claim.key))
	project, known := l.remembered(hash)
	if !known {
		if !allow(l.perClient, peer) {
			return client, false
		}
		var valid bool
		project, valid = l.keyProject(r.Context(), claim.key)
		if !valid || project == "" {
			return client, true
		}
		l.remember(hash, project)
	}
	client.Project, client.IP = project, claim.ip
	return client, allow(l.perClient, client.Key(project)) && allow(l.perProject, project)
}

func allow(rl *rateLimiter, key string) bool { return rl == nil || rl.allow(key) }

func (l *clientLimits) remembered(hash [sha256.Size]byte) (project string, ok bool) {
	l.mu.Lock()
	defer l.mu.Unlock()
	k, ok := l.known[hash]
	if !ok || !l.now().Before(k.until) {
		return "", false
	}
	return k.project, true
}

func (l *clientLimits) remember(hash [sha256.Size]byte, project string) {
	l.mu.Lock()
	defer l.mu.Unlock()
	now := l.now()
	for h, k := range l.known {
		if !now.Before(k.until) {
			delete(l.known, h)
		}
	}
	l.known[hash] = knownKey{project: project, until: now.Add(keyProjectTTL)}
}
