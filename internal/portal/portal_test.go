package portal

import (
	"context"
	"encoding/json"
	"net"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/butageek/linkport/internal/core"
	"github.com/butageek/linkport/internal/paths"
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

func TestRulesAuditEndpoint(t *testing.T) {
	configHome := t.TempDir()
	t.Setenv("XDG_CONFIG_HOME", configHome)
	t.Setenv("APPDATA", configHome)

	cfg := core.DefaultConfig()
	cfg.Browsers["ff"] = core.Browser{
		DisplayName: "Firefox",
		Exe:         "firefox.exe",
		Args:        []string{"{url}"},
	}
	cfg.Rules = []core.Rule{
		{Name: "first", Enabled: true, HostGlob: "example.com", Target: "ff"},
		{Name: "dup", Enabled: true, HostGlob: "*.example.com", Target: "ff"},
		{Name: "broken", Enabled: true, HostGlob: "broken.example", Target: "ghost"},
	}
	if err := core.SaveConfig(paths.ConfigPath(), cfg); err != nil {
		t.Fatalf("SaveConfig: %v", err)
	}

	state := NewState("secret-token", 14200, nil)
	h := NewHandler(state)

	req := httptest.NewRequest(http.MethodGet, "http://127.0.0.1:14200/api/rules/audit", nil)
	req.Host = "127.0.0.1:14200"
	rec := httptest.NewRecorder()
	h.ServeHTTP(rec, req)
	if rec.Code != http.StatusUnauthorized {
		t.Fatalf("expected 401 without token, got %d", rec.Code)
	}

	req = httptest.NewRequest(http.MethodGet, "http://127.0.0.1:14200/api/rules/audit", nil)
	req.Host = "127.0.0.1:14200"
	req.Header.Set("Authorization", "Bearer secret-token")
	rec = httptest.NewRecorder()
	h.ServeHTTP(rec, req)
	if rec.Code != http.StatusOK {
		t.Fatalf("expected 200 with token, got %d: %s", rec.Code, rec.Body.String())
	}
	var report core.RuleAuditReport
	if err := json.Unmarshal(rec.Body.Bytes(), &report); err != nil {
		t.Fatalf("decode audit report: %v", err)
	}
	if len(report.Duplicates) != 1 || report.Duplicates[0].Keep.Index != 0 ||
		len(report.Duplicates[0].Remove) != 1 || report.Duplicates[0].Remove[0].Index != 1 {
		t.Fatalf("unexpected duplicates: %+v", report.Duplicates)
	}
	if report.Conflicts == nil {
		t.Fatal("expected conflicts to encode as [] not null")
	}
	if len(report.Conflicts) != 0 {
		t.Fatalf("unexpected conflicts: %+v", report.Conflicts)
	}
	if len(report.Dead) != 1 || report.Dead[0].Index != 2 || report.Dead[0].Name != "broken" {
		t.Fatalf("unexpected dead: %+v", report.Dead)
	}
	if len(report.Dead[0].Reasons) == 0 {
		t.Fatalf("expected dead reason: %+v", report.Dead[0])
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
		_ = srv.Shutdown(context.Background())
	}()

	out, err := requestQuitAt(addr, tokPath)
	if err != nil {
		t.Fatalf("requestQuitAt: %v", err)
	}
	if out != QuitStopped {
		t.Fatalf("got %v, want QuitStopped", out)
	}
}
