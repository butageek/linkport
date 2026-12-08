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
				host, _, splitErr := net.SplitHostPort(addr)
				if splitErr != nil {
					return nil, splitErr
				}
				if ip, parseErr := netip.ParseAddr(host); parseErr == nil {
					if isPrivateAddr(ip) {
						return nil, errors.New("disallowed target address")
					}
				} else {
					ips, lookupErr := net.DefaultResolver.LookupNetIP(ctx, "ip", host)
					if lookupErr != nil || len(ips) == 0 {
						return nil, errors.New("dns lookup failed")
					}
					for _, ip := range ips {
						if isPrivateAddr(ip) {
							return nil, errors.New("disallowed resolved address")
						}
					}
				}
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
	ips, err := net.DefaultResolver.LookupNetIP(context.Background(), "ip", host)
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
		// CGNAT 100.64.0.0/10
		if b[0] == 100 && (b[1]&0xc0) == 64 {
			return true
		}
		// Broadcast 255.255.255.255
		if b == [4]byte{255, 255, 255, 255} {
			return true
		}
	}
	return false
}
