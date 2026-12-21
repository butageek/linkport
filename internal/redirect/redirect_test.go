package redirect

import (
	"context"
	"fmt"
	"net/http"
	"net/http/httptest"
	"net/netip"
	"net/url"
	"strings"
	"testing"
)

func TestFollowsLocalRedirectChain(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/start" {
			w.Header().Set("Location", "/final?x=1")
			w.WriteHeader(http.StatusFound)
			return
		}
		_, _ = w.Write([]byte("ok"))
	}))
	defer srv.Close()

	if got := resolveWithPolicy(srv.URL+"/start", true); got != srv.URL+"/final?x=1" {
		t.Fatalf("got %q, want %q", got, srv.URL+"/final?x=1")
	}
	if got := resolveWithPolicy(srv.URL+"/already-final", true); got != "" {
		t.Fatalf("expected empty for non-redirect, got %q", got)
	}
	if got := Resolve(srv.URL + "/start"); got != "" {
		t.Fatalf("public Resolve must block loopback, got %q", got)
	}
}

func TestRejectsNonWebSchemesAndPrivateTargets(t *testing.T) {
	bad := []string{
		"file:///C:/Windows/System32/calc.exe",
		"javascript:alert(1)",
		"http://127.0.0.1:14200/api/ping",
		"http://[::1]:14200/",
		"http://169.254.169.254/latest/meta-data/",
		"http://10.0.0.1/",
		"http://192.168.1.1/",
		"http://100.64.0.1/",
		"http://localhost:14200/",
		"http://sub.localhost/",
		"http://0.1.2.3/",
		"http://192.0.0.1/",
		"http://198.18.0.1/",
		"http://240.0.0.1/",
		"http://[64:ff9b::127.0.0.1]/",
		"http://[64:ff9b:1::10.0.0.1]/",
	}
	for _, raw := range bad {
		u, err := url.Parse(raw)
		if err != nil {
			t.Fatalf("parse %q: %v", raw, err)
		}
		if isAllowedURL(u, false) {
			t.Errorf("should reject %q", raw)
		}
	}
}

func TestIsPrivateAddrAdditionalRanges(t *testing.T) {
	blocked := []string{
		"0.1.2.3",
		"0.0.0.0",
		"192.0.0.1",
		"192.0.0.170",
		"198.18.0.1",
		"198.19.255.255",
		"240.0.0.1",
		"255.255.255.254",
		"64:ff9b::127.0.0.1",
		"64:ff9b::8.8.8.8",
		"64:ff9b:1::127.0.0.1",
		"64:ff9b:1:abcd::1",
	}
	for _, raw := range blocked {
		ip, err := netip.ParseAddr(raw)
		if err != nil {
			t.Fatalf("parse %q: %v", raw, err)
		}
		if !isPrivateAddr(ip) {
			t.Errorf("expected %s to be blocked", raw)
		}
	}
	allowed := []string{
		"8.8.8.8",
		"1.1.1.1",
		"192.0.1.1",
		"198.17.0.1",
		"198.20.0.1",
		"223.0.0.1",
		"64:ff9c::1",
		"64:ff9b:2::1",
	}
	for _, raw := range allowed {
		ip, err := netip.ParseAddr(raw)
		if err != nil {
			t.Fatalf("parse %q: %v", raw, err)
		}
		if isPrivateAddr(ip) {
			t.Errorf("expected %s to be allowed", raw)
		}
	}
}

// TestPinnedDialingUsesValidatedIPs verifies DialContext dials the IP it
// validated, never re-resolving the hostname (DNS-rebinding TOCTOU).
func TestPinnedDialingUsesValidatedIPs(t *testing.T) {
	orig := lookupNetIP
	defer func() { lookupNetIP = orig }()
	calls := 0
	lookupNetIP = func(_ context.Context, _, _ string) ([]netip.Addr, error) {
		calls++
		if calls == 1 {
			// First (=only) dial-phase lookup: public addresses, in order.
			return []netip.Addr{netip.MustParseAddr("93.184.216.34"), netip.MustParseAddr("8.8.8.8")}, nil
		}
		// A rebinding second lookup would return loopback; it must never happen.
		return []netip.Addr{netip.MustParseAddr("127.0.0.1")}, nil
	}
	addrs, err := pinnedDialAddrs(context.Background(), "example.com:443")
	if err != nil {
		t.Fatalf("pinnedDialAddrs: %v", err)
	}
	want := []string{"93.184.216.34:443", "8.8.8.8:443"}
	if fmt.Sprint(addrs) != fmt.Sprint(want) {
		t.Fatalf("got %v, want %v", addrs, want)
	}
	if calls != 1 {
		t.Fatalf("lookup called %d times, want exactly 1 (no re-resolution)", calls)
	}
	for _, a := range addrs {
		if strings.Contains(a, "example.com") {
			t.Fatalf("pinned addr %q still contains hostname", a)
		}
	}

	// Rebinding to a private IP on the single lookup must be rejected.
	lookupNetIP = func(_ context.Context, _, _ string) ([]netip.Addr, error) {
		return []netip.Addr{netip.MustParseAddr("127.0.0.1")}, nil
	}
	if _, err := pinnedDialAddrs(context.Background(), "example.com:443"); err == nil {
		t.Fatal("expected private resolved address to be rejected")
	}
	// Literal IPs are checked, not dialed blindly.
	if _, err := pinnedDialAddrs(context.Background(), "127.0.0.1:443"); err == nil {
		t.Fatal("expected private literal IP to be rejected")
	}
	got, err := pinnedDialAddrs(context.Background(), "8.8.8.8:443")
	if err != nil || len(got) != 1 || got[0] != "8.8.8.8:443" {
		t.Fatalf("literal public IP: got %v err %v", got, err)
	}
}

func TestRefusesRedirectToFileScheme(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Location", "file:///C:/evil.exe")
		w.WriteHeader(http.StatusFound)
	}))
	defer srv.Close()

	if got := resolveWithPolicy(srv.URL+"/x", true); got != "" {
		t.Fatalf("expected empty on file:// redirect, got %q", got)
	}
}
