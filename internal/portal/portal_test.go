package portal

import (
	"net"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestHostHeaderValidation(t *testing.T) {
	good := []string{
		"127.0.0.1",
		"127.0.0.1:14200",
		"localhost",
		"LOCALHOST:14200",
		"[::1]",
		"[::1]:14200",
	}
	for _, h := range good {
		if !IsLocalHostHeader(h) {
			t.Errorf("expected ok: %q", h)
		}
	}
	bad := []string{
		"evil.com",
		"evil.com:14200",
		"localhost.evil.com",
		"127.0.0.1.evil.com",
		"[::1]evil",
		"",
	}
	for _, h := range bad {
		if IsLocalHostHeader(h) {
			t.Errorf("expected reject: %q", h)
		}
	}
}

func TestAuthAndHostMiddleware(t *testing.T) {
	state := NewState("secret-token", 14200, nil)
	h := NewHandler(state)

	// Evil Host header -> 403
	req := httptest.NewRequest(http.MethodGet, "http://evil.com/api/ping", nil)
	req.Host = "evil.com"
	rec := httptest.NewRecorder()
	h.ServeHTTP(rec, req)
	if rec.Code != http.StatusForbidden {
		t.Fatalf("expected 403 for evil host, got %d", rec.Code)
	}

	// Ping is unauthenticated on localhost -> 200
	req = httptest.NewRequest(http.MethodGet, "http://127.0.0.1:14200/api/ping", nil)
	req.Host = "127.0.0.1:14200"
	rec = httptest.NewRecorder()
	h.ServeHTTP(rec, req)
	if rec.Code != http.StatusOK || !strings.Contains(rec.Body.String(), `"app":"linkport"`) {
		t.Fatalf("unexpected ping response: %d %s", rec.Code, rec.Body.String())
	}

	// Protected route without token -> 401
	req = httptest.NewRequest(http.MethodGet, "http://127.0.0.1:14200/api/status", nil)
	req.Host = "127.0.0.1:14200"
	rec = httptest.NewRecorder()
	h.ServeHTTP(rec, req)
	if rec.Code != http.StatusUnauthorized {
		t.Fatalf("expected 401 without token, got %d", rec.Code)
	}

	// Protected route with valid Bearer token -> 200
	req = httptest.NewRequest(http.MethodGet, "http://127.0.0.1:14200/api/status", nil)
	req.Host = "127.0.0.1:14200"
	req.Header.Set("Authorization", "Bearer secret-token")
	rec = httptest.NewRecorder()
	h.ServeHTTP(rec, req)
	if rec.Code != http.StatusOK {
		t.Fatalf("expected 200 with token, got %d: %s", rec.Code, rec.Body.String())
	}
}

func TestRequestQuitWithoutDaemonIsNotRunning(t *testing.T) {
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	addr := ln.Addr().String()
	_ = ln.Close()

	tokPath := filepath.Join(t.TempDir(), "token")
	out, err := requestQuitAt(addr, tokPath)
	if err != nil {
		t.Fatalf("unexpected err: %v", err)
	}
	if out != QuitNotRunning {
		t.Fatalf("got %v, want QuitNotRunning", out)
	}
}

func TestRequestQuitSendsBearerTokenAndWaitsForShutdown(t *testing.T) {
	tokPath := filepath.Join(t.TempDir(), "token")
	if err := os.WriteFile(tokPath, []byte("test-token\n"), 0o600); err != nil {
		t.Fatal(err)
	}

	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	addr := ln.Addr().String()

	state := NewState("test-token", 0, nil)
	srv := &http.Server{Handler: NewHandler(state)}
	go func() {
		_ = srv.Serve(ln)
	}()
	go func() {
		<-state.QuitChan()
		_ = srv.Close()
	}()

	out, err := requestQuitAt(addr, tokPath)
	if err != nil {
		t.Fatalf("requestQuitAt: %v", err)
	}
	if out != QuitStopped {
		t.Fatalf("got %v, want QuitStopped", out)
	}
}
