package redirect

import (
	"context"
	"errors"
	"net"
	"net/http"
	"net/netip"
	"net/url"
	"strings"
	"time"
)

const (
	maxHops   = 5
	timeout   = 5 * time.Second
	browserUA = "Mozilla/5.0 (Windows NT 10.0; Win64; x64) AppleWebKit/537.36 " +
		"(KHTML, like Gecko) Chrome/128.0.0.0 Safari/537.36"
)

// lookupNetIP is indirected so tests can stub DNS (rebinding scenarios).
// The default delegates to net.DefaultResolver at call time so a
// replaced DefaultResolver is honored.
var lookupNetIP = func(ctx context.Context, network, host string) ([]netip.Addr, error) {
	return net.DefaultResolver.LookupNetIP(ctx, network, host)
}

// Resolve follows HTTP 3xx Location headers starting at start without reading
// response bodies. Returns the final URL when at least one redirect happened,
// or "" on error, no redirect, non-web schemes, or private/loopback targets.
func Resolve(start string) string {
	return resolveWithPolicy(start, false)
}

func resolveWithPolicy(start string, allowPrivate bool) string {
	startURL, err := url.Parse(start)
	if err != nil || !isAllowedURL(startURL, allowPrivate) {
		return ""
	}

	dialer := &net.Dialer{Timeout: timeout}
	transport := &http.Transport{
		DialContext: func(ctx context.Context, network, addr string) (net.Conn, error) {
			if !allowPrivate {
				// Pin the validated IPs: never re-resolve addr, or a
				// rebinding DNS server can swap in a private IP between
				// the check above and the dial.
				addrs, err := pinnedDialAddrs(ctx, addr)
				if err != nil {
					return nil, err
				}
				var lastErr error
				for _, pinned := range addrs {
					conn, dialErr := dialer.DialContext(ctx, network, pinned)
					if dialErr == nil {
						return conn, nil
					}
					lastErr = dialErr
				}
				return nil, lastErr
			}
			return dialer.DialContext(ctx, network, addr)
		},
		DisableKeepAlives: true,
	}
	client := &http.Client{
		Timeout:   timeout,
		Transport: transport,
		CheckRedirect: func(*http.Request, []*http.Request) error {
			return http.ErrUseLastResponse
		},
	}

	current := startURL
	hopped := false
	for range maxHops {
		loc := hop(client, current.String())
		if loc == "" {
			break
		}
		ref, err := url.Parse(loc)
		if err != nil {
			break
		}
		next := current.ResolveReference(ref)
		if !isAllowedURL(next, allowPrivate) {
			break
		}
		if next.String() == current.String() {
			break
		}
		current = next
		hopped = true
	}
	if !hopped {
		return ""
	}
	return current.String()
}

// pinnedDialAddrs resolves addr once, rejects any private result, and
// returns dialable IP:port strings built from the validated IPs.
func pinnedDialAddrs(ctx context.Context, addr string) ([]string, error) {
	host, port, err := net.SplitHostPort(addr)
	if err != nil {
		return nil, err
	}
	if ip, parseErr := netip.ParseAddr(host); parseErr == nil {
		if isPrivateAddr(ip) {
			return nil, errors.New("disallowed target address")
		}
		return []string{net.JoinHostPort(ip.String(), port)}, nil
	}
	ips, lookupErr := lookupNetIP(ctx, "ip", host)
	if lookupErr != nil || len(ips) == 0 {
		return nil, errors.New("dns lookup failed")
	}
	addrs := make([]string, 0, len(ips))
	for _, ip := range ips {
		if isPrivateAddr(ip) {
			return nil, errors.New("disallowed resolved address")
		}
		addrs = append(addrs, net.JoinHostPort(ip.String(), port))
	}
	return addrs, nil
}

func hop(client *http.Client, target string) string {
	req, err := http.NewRequest(http.MethodGet, target, nil)
	if err != nil {
		return ""
	}
	req.Header.Set("User-Agent", browserUA)
	resp, err := client.Do(req)
	if err != nil {
		return ""
	}
	_ = resp.Body.Close()
	if resp.StatusCode >= 300 && resp.StatusCode < 400 {
		return resp.Header.Get("Location")
	}
	return ""
}

func isAllowedURL(u *url.URL, allowPrivate bool) bool {
	if u == nil {
		return false
	}
	scheme := strings.ToLower(u.Scheme)
	if scheme != "http" && scheme != "https" {
		return false
	}
	host := u.Hostname()
	if host == "" {
		return false
	}
	if allowPrivate {
		return true
	}
	if ip, err := netip.ParseAddr(host); err == nil {
		return !isPrivateAddr(ip)
	}
	d := strings.ToLower(strings.TrimRight(host, "."))
	if d == "" || d == "localhost" || strings.HasSuffix(d, ".localhost") {
		return false
	}
	ctx, cancel := context.WithTimeout(context.Background(), timeout)
	defer cancel()
	ips, err := net.DefaultResolver.LookupNetIP(ctx, "ip", host)
	if err != nil || len(ips) == 0 {
		return false
	}
	for _, ip := range ips {
		if isPrivateAddr(ip) {
			return false
		}
	}
	return true
}

func isPrivateAddr(ip netip.Addr) bool {
	ip = ip.Unmap()
	if ip.IsLoopback() || ip.IsPrivate() || ip.IsLinkLocalUnicast() ||
		ip.IsLinkLocalMulticast() || ip.IsMulticast() || ip.IsUnspecified() {
		return true
	}
	if ip.Is4() {
		b := ip.As4()
		// 0.0.0.0/8 ("this network")
		if b[0] == 0 {
			return true
		}
		// CGNAT 100.64.0.0/10
		if b[0] == 100 && (b[1]&0xc0) == 64 {
			return true
		}
		// 192.0.0.0/24 (IETF special-purpose, incl. NAT64 DNS addresses)
		if b[0] == 192 && b[1] == 0 && b[2] == 0 {
			return true
		}
		// 198.18.0.0/15 (benchmarking)
		if b[0] == 198 && (b[1]&0xfe) == 18 {
			return true
		}
		// 240.0.0.0/4 (reserved; includes the limited broadcast)
		if (b[0] & 0xf0) == 240 {
			return true
		}
		// Broadcast 255.255.255.255
		if b == [4]byte{255, 255, 255, 255} {
			return true
		}
	}
	if ip.Is6() {
		b := ip.As16()
		// NAT64 well-known 64:ff9b::/96 and local-use 64:ff9b:1::/48 embed
		// an IPv4 target, so the whole prefix is disallowed.
		if b[0] == 0x00 && b[1] == 0x64 && b[2] == 0xff && b[3] == 0x9b {
			wellKnown := b[4] == 0 && b[5] == 0 && b[6] == 0 && b[7] == 0 &&
				b[8] == 0 && b[9] == 0 && b[10] == 0 && b[11] == 0
			localUse := b[4] == 0 && b[5] == 1
			if wellKnown || localUse {
				return true
			}
		}
	}
	return false
}
