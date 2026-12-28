// Package netguard keeps calls to URLs that customers typed, like a webhook's,
// on the public internet. CheckURL screens a URL when it is saved, and NewClient
// returns an HTTP client that refuses to connect to a non-public address,
// so a host that resolves (or later rebinds) to an internal IP still can't
// be reached.
//
// Trusted lists the internal hosts the operator allows anyway, e.g. a
// sibling service on the same Docker network when running on a VPS.
package netguard

import (
	"context"
	"errors"
	"fmt"
	"net"
	"net/http"
	"net/netip"
	"net/url"
	"strings"
	"syscall"
	"time"
)

var ErrNotPublic = errors.New("address is not public")

// blocked are the ranges that aren't publicly routable beyond what netip's
// own predicates cover (loopback, private, link-local, multicast,
// unspecified).
var blocked = []netip.Prefix{
	netip.MustParsePrefix("0.0.0.0/8"),       // "this network"
	netip.MustParsePrefix("100.64.0.0/10"),   // carrier-grade NAT
	netip.MustParsePrefix("192.0.0.0/24"),    // IETF protocol assignments
	netip.MustParsePrefix("192.0.2.0/24"),    // TEST-NET-1
	netip.MustParsePrefix("198.18.0.0/15"),   // benchmarking
	netip.MustParsePrefix("198.51.100.0/24"), // TEST-NET-2
	netip.MustParsePrefix("203.0.113.0/24"),  // TEST-NET-3
	netip.MustParsePrefix("240.0.0.0/4"),     // reserved, broadcast
	netip.MustParsePrefix("64:ff9b::/96"),    // NAT64, can embed an internal IPv4
	netip.MustParsePrefix("64:ff9b:1::/48"),  // local-use NAT64
	netip.MustParsePrefix("2001:db8::/32"),   // documentation
}

// IsPublic reports whether ip is a publicly routable unicast address.
func IsPublic(ip netip.Addr) bool {
	ip = ip.Unmap()
	if !ip.IsValid() || ip.IsLoopback() || ip.IsPrivate() || ip.IsUnspecified() ||
		ip.IsLinkLocalUnicast() || ip.IsLinkLocalMulticast() ||
		ip.IsInterfaceLocalMulticast() || ip.IsMulticast() {
		return false
	}
	for _, p := range blocked {
		if p.Contains(ip) {
			return false
		}
	}
	return true
}

// Trusted is the operator's allowlist of internal destinations: hostnames
// (matched exactly) and IP prefixes. The zero value trusts nothing.
type Trusted struct {
	hosts map[string]bool
	nets  []netip.Prefix
}

// ParseTrusted reads a comma-separated list of hostnames, IPs and CIDRs,
// e.g. "univents,10.0.0.0/8".
func ParseTrusted(list string) (Trusted, error) {
	t := Trusted{hosts: map[string]bool{}}
	for item := range strings.SplitSeq(list, ",") {
		item = strings.TrimSuffix(strings.ToLower(strings.TrimSpace(item)), ".")
		switch {
		case item == "":
		case strings.Contains(item, "/"):
			p, err := netip.ParsePrefix(item)
			if err != nil {
				return Trusted{}, fmt.Errorf("trusted host %q: %w", item, err)
			}
			t.nets = append(t.nets, p.Masked())
		default:
			ip, err := netip.ParseAddr(item)
			if err == nil {
				t.nets = append(t.nets, netip.PrefixFrom(ip.Unmap(), ip.Unmap().BitLen()))
				continue
			}
			t.hosts[item] = true
		}
	}
	return t, nil
}

func (t Trusted) trustsHost(host string) bool {
	return t.hosts[strings.TrimSuffix(strings.ToLower(host), ".")]
}

func (t Trusted) trustsIP(ip netip.Addr) bool {
	ip = ip.Unmap()
	for _, p := range t.nets {
		if p.Contains(ip) {
			return true
		}
	}
	return false
}

func (t Trusted) allows(ip netip.Addr) bool { return IsPublic(ip) || t.trustsIP(ip) }

// CheckURL screens a tenant URL before it is saved: it must be https, and
// its host can't be an internal name or a non-public IP literal, unless t
// trusts the host (then http is fine too, as inside a Docker network).
// Hostnames aren't resolved here; the client from NewClient checks the IP
// it actually connects to.
func (t Trusted) CheckURL(raw string) error {
	u, err := url.Parse(raw)
	if err != nil {
		return fmt.Errorf("%w: %w", ErrNotPublic, err)
	}
	host := strings.TrimSuffix(strings.ToLower(u.Hostname()), ".")
	if host == "" {
		return fmt.Errorf("%w: the URL has no host", ErrNotPublic)
	}
	ip, ipErr := netip.ParseAddr(host)
	trusted := t.trustsHost(host) || (ipErr == nil && t.trustsIP(ip))
	if u.Scheme != "https" && (!trusted || u.Scheme != "http") {
		return fmt.Errorf("%w: the URL must use https", ErrNotPublic)
	}
	if trusted {
		return nil
	}
	if ipErr == nil {
		if !IsPublic(ip) {
			return fmt.Errorf("%w: %s", ErrNotPublic, ip)
		}
		return nil
	}
	if host == "localhost" || strings.HasSuffix(host, ".localhost") ||
		strings.HasSuffix(host, ".internal") || strings.HasSuffix(host, ".local") ||
		!strings.Contains(host, ".") {
		return fmt.Errorf("%w: %s", ErrNotPublic, host)
	}
	return nil
}

// control runs after DNS resolution, right before each connect, so it sees
// the IP actually dialed.
func (t Trusted) control(_, address string, _ syscall.RawConn) error {
	ap, err := netip.ParseAddrPort(address)
	if err != nil {
		return fmt.Errorf("%w: %s", ErrNotPublic, address)
	}
	if !t.allows(ap.Addr()) {
		return fmt.Errorf("%w: %s", ErrNotPublic, ap.Addr())
	}
	return nil
}

// NewClient returns a client for calls to those URLs: it connects only to
// public IPs or ones t trusts (a trusted hostname may resolve anywhere),
// ignores proxy settings (a proxy would hide the real target from the check)
// and doesn't follow redirects: the answer is the redirect itself.
func (t Trusted) NewClient(timeout time.Duration) *http.Client {
	open := &net.Dialer{Timeout: 10 * time.Second, KeepAlive: 30 * time.Second}
	guarded := &net.Dialer{Timeout: 10 * time.Second, KeepAlive: 30 * time.Second, Control: t.control}
	dial := func(ctx context.Context, network, addr string) (net.Conn, error) {
		host, _, err := net.SplitHostPort(addr)
		if err == nil && t.trustsHost(host) {
			return open.DialContext(ctx, network, addr)
		}
		return guarded.DialContext(ctx, network, addr)
	}
	transport := &http.Transport{
		Proxy:                 nil,
		DialContext:           dial,
		ForceAttemptHTTP2:     true,
		MaxIdleConns:          100,
		IdleConnTimeout:       90 * time.Second,
		TLSHandshakeTimeout:   10 * time.Second,
		ExpectContinueTimeout: time.Second,
	}
	return &http.Client{
		Transport:     transport,
		Timeout:       timeout,
		CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse },
	}
}
