package redirect

import (
	"net/http"
	"net/http/httptest"
	"net/url"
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
