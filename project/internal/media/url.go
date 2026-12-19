package media

import (
	"net"
	"net/netip"
	"net/url"
	"strings"
)

// ValidateURL is a *syntactic* gate only: a future downloader must also check
// every resolved address at connect time, pin the checked IP when dialing, and
// run CheckRedirect for each redirect. Do not fetch solely on this result.
// Exact hostname allowlists are operator-owned, not client-provided.
func ValidateURL(raw string, hosts []string) error {
	if !validHosts(hosts) || len(hosts) == 0 || len(raw) == 0 || len(raw) > 4096 || strings.TrimSpace(raw) != raw || strings.ContainsAny(raw, "\x00\r\n\\") {
		return ErrDenied
	}
	u, err := url.Parse(raw)
	if err != nil || u.Opaque != "" || u.Scheme != "https" && u.Scheme != "http" || u.User != nil || u.Fragment != "" || u.RawFragment != "" || u.Host == "" || u.Hostname() == "" || u.Port() != "" || !u.IsAbs() {
		return ErrDenied
	}
	// Prevent host syntax ambiguity (percent escapes, trailing dot, IDN, IPv6,
	// number-only alternative IP notation), and reject every IP literal.
	host := u.Hostname()
	if u.Host != host || !validHost(host) {
		return ErrDenied
	}
	if _, err := netip.ParseAddr(host); err == nil {
		return ErrDenied
	}
	allowed := false
	for _, h := range hosts {
		if h == host {
			allowed = true
			break
		}
	}
	if !allowed {
		return ErrDenied
	}
	if strings.ContainsAny(u.EscapedPath(), "\r\n") || strings.ContainsAny(u.RawQuery, "\r\n") {
		return ErrDenied
	}
	return nil
}

func validHosts(hosts []string) bool {
	if len(hosts) > 32 {
		return false
	}
	seen := map[string]bool{}
	for _, h := range hosts {
		if !validHost(h) || seen[h] {
			return false
		}
		seen[h] = true
	}
	return true
}

func validHost(h string) bool {
	if len(h) < 4 || len(h) > 253 || h != strings.ToLower(h) || strings.HasSuffix(h, ".") || !strings.Contains(h, ".") || strings.Contains(h, "..") {
		return false
	}
	for _, label := range strings.Split(h, ".") {
		if label == "" || len(label) > 63 || label[0] == '-' || label[len(label)-1] == '-' {
			return false
		}
		for _, ch := range label {
			if !(ch >= 'a' && ch <= 'z' || ch >= '0' && ch <= '9' || ch == '-') {
				return false
			}
		}
	}
	if h == "localhost" || strings.HasSuffix(h, ".localhost") || strings.HasSuffix(h, ".local") || strings.HasSuffix(h, ".internal") || strings.HasSuffix(h, ".test") || strings.HasSuffix(h, ".invalid") || strings.HasSuffix(h, ".example") {
		return false
	}
	// Numeric last labels permit legacy numeric IP interpretations.
	last := h[strings.LastIndexByte(h, '.')+1:]
	if strings.Trim(last, "0123456789") == "" {
		return false
	}
	return true
}

// ValidateResolvedIP is required immediately before opening a pinned socket.
// It does not perform DNS lookup or connect. In particular DNS rebinding must
// not be able to substitute another address after this check.
func ValidateResolvedIP(ip net.IP) error {
	a, ok := netip.AddrFromSlice(ip)
	if !ok {
		return ErrDenied
	}
	a = a.Unmap()
	if !a.IsGlobalUnicast() || a.IsPrivate() || a.IsLoopback() || a.IsLinkLocalUnicast() || a.IsLinkLocalMulticast() || a.IsMulticast() {
		return ErrDenied
	}
	// Go's global-unicast test does not exclude all special-use allocations.
	blocked := []netip.Prefix{
		netip.MustParsePrefix("0.0.0.0/8"), netip.MustParsePrefix("100.64.0.0/10"),
		netip.MustParsePrefix("192.0.0.0/24"), netip.MustParsePrefix("192.0.2.0/24"),
		netip.MustParsePrefix("198.18.0.0/15"), netip.MustParsePrefix("198.51.100.0/24"),
		netip.MustParsePrefix("203.0.113.0/24"), netip.MustParsePrefix("224.0.0.0/4"),
		netip.MustParsePrefix("240.0.0.0/4"), netip.MustParsePrefix("2001:db8::/32"),
		netip.MustParsePrefix("2001::/32"), netip.MustParsePrefix("fc00::/7"),
	}
	for _, p := range blocked {
		if p.Contains(a) {
			return ErrDenied
		}
	}
	return nil
}
