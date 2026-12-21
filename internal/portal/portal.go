package portal

import (
	"context"
	"crypto/subtle"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"net"
	"net/http"
	"os"
	"path"
	"runtime"
	"runtime/debug"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/butageek/linkport/internal/core"
	"github.com/butageek/linkport/internal/open"
	"github.com/butageek/linkport/internal/paths"
	"github.com/butageek/linkport/internal/service"
	"github.com/butageek/linkport/internal/update"
	"github.com/butageek/linkport/internal/version"
	"github.com/butageek/linkport/internal/win"
)

// QuitOutcome reports the result of RequestQuit.
type QuitOutcome int

const (
	QuitStopped QuitOutcome = iota
	QuitNotRunning
)

// Hooks lets the platform tray attach to portal lifecycle events without
// creating an import cycle.
type Hooks struct {
	OnUpdateChecked       func()
	OnUpdateInstalling    func()
	OnUpdateInstallFailed func()
}

// ServerState holds runtime state shared across HTTP handlers and tray callbacks.
type ServerState struct {
	Token string
	Port  uint16
	Svc   *service.Service
	Hooks Hooks

	quitOnce sync.Once
	quitCh   chan struct{}
}

func NewState(token string, port uint16, svc *service.Service) *ServerState {
	if svc == nil {
		svc = service.New()
	}
	return &ServerState{
		Token:  token,
		Port:   port,
		Svc:    svc,
		quitCh: make(chan struct{}),
	}
}

func (s *ServerState) PortalURL() string {
	return fmt.Sprintf("http://127.0.0.1:%d/?token=%s", s.Port, s.Token)
}

func (s *ServerState) RequestQuit() {
	s.quitOnce.Do(func() {
		close(s.quitCh)
	})
}

func (s *ServerState) QuitChan() <-chan struct{} {
	return s.quitCh
}

// Serve runs the localhost HTTP portal until state.RequestQuit() is called.
// onReady, if non-nil, is invoked once the listener is bound and returns an
// optional cleanup function called after the HTTP server shuts down.
func Serve(portOverride uint16, openBrowser bool, onReady func(*ServerState) func()) error {
	debug.SetGCPercent(20)
	debug.SetMemoryLimit(12 << 20)
	cfg := paths.LoadOrDefault()
	port := cfg.Portal.Port
	if port == 0 {
		port = 14200
	}
	if portOverride != 0 {
		port = portOverride
	}

	tokenExisted := paths.FileExists(paths.TokenPath())
	token, err := paths.EnsureToken()
	if err != nil {
		return err
	}

	state := NewState(token, port, service.New())
	addr := fmt.Sprintf("127.0.0.1:%d", port)
	ln, err := net.Listen("tcp", addr)
	if err != nil {
		return fmt.Errorf("failed to bind %s: %w", addr, err)
	}

	fmt.Printf("Linkport portal listening on http://%s\n", addr)
	fmt.Printf("Manage your rules at %s\n", state.PortalURL())

	var cleanup func()
	if onReady != nil {
		cleanup = onReady(state)
	}
	if cleanup != nil {
		defer cleanup()
	}

	if openBrowser {
		OpenPortalURL(state.Port, state.Token)
	} else if runtime.GOOS == "windows" && !tokenExisted {
		// First run ever on Windows: pop the portal so setup can begin.
		OpenPortalURL(state.Port, state.Token)
	}

	// Startup update check (config-gated; off the hot path).
	if cfg.CheckUpdates {
		go func() {
			res := state.Svc.CheckUpdate()
			if res.Available {
				fmt.Printf("linkport: update available: v%s (running v%s) — see the tray menu or Settings\n", res.Latest, res.Current)
			}
			if state.Hooks.OnUpdateChecked != nil {
				state.Hooks.OnUpdateChecked()
			}
		}()
	}

	// Self-heal Windows registration and Start Menu shortcut on startup.
	if runtime.GOOS == "windows" {
		go func() {
			if exe := open.MainBinaryPath(); exe != "" {
				moved := open.HealWindowsRegistration()
				var sErr error
				if moved {
					sErr = win.RefreshStartMenuShortcut(exe)
				} else {
					sErr = win.EnsureStartMenuShortcut(exe)
				}
				if sErr != nil {
					fmt.Fprintf(os.Stderr, "linkport: start menu shortcut: %v\n", sErr)
				}
			}
		}()
	}

	srv := &http.Server{
		Handler:           NewHandler(state),
		ReadHeaderTimeout: 10 * time.Second,
	}

	errCh := make(chan error, 1)
	go func() {
		if err := srv.Serve(ln); err != nil && !errors.Is(err, http.ErrServerClosed) {
			errCh <- err
		}
		close(errCh)
	}()

	select {
	case err := <-errCh:
		return err
	case <-state.QuitChan():
		ctx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
		defer cancel()
		_ = srv.Shutdown(ctx)
		return nil
	}
}

// NewHandler constructs the HTTP handler with DNS-rebinding Host validation,
// bearer token auth on protected /api/* routes, and embedded SPA fallback.
func NewHandler(state *ServerState) http.Handler {
	mux := http.NewServeMux()
	assets := portalAssets()

	mux.HandleFunc("GET /api/ping", func(w http.ResponseWriter, r *http.Request) {
		writeJSON(w, http.StatusOK, map[string]any{
			"ok":      true,
			"app":     "linkport",
			"version": version.Version,
		})
	})

	protected := func(h http.HandlerFunc) http.HandlerFunc {
		return requireAuth(state.Token, h)
	}

	mux.HandleFunc("GET /api/status", protected(func(w http.ResponseWriter, r *http.Request) {
		writeJSON(w, http.StatusOK, state.Svc.Status(state.PortalURL()))
	}))

	mux.HandleFunc("GET /api/config", protected(func(w http.ResponseWriter, r *http.Request) {
		cfg, err := state.Svc.GetConfig()
		if err != nil {
			http.Error(w, err.Error(), http.StatusInternalServerError)
			return
		}
		writeJSON(w, http.StatusOK, normalizeConfigForJSON(cfg))
	}))

	mux.HandleFunc("PUT /api/config", protected(func(w http.ResponseWriter, r *http.Request) {
		var cfg core.Config
		if err := json.NewDecoder(io.LimitReader(r.Body, 4<<20)).Decode(&cfg); err != nil {
			http.Error(w, err.Error(), http.StatusBadRequest)
			return
		}
		if cfg.Browsers == nil {
			cfg.Browsers = map[string]core.Browser{}
		}
		saved, warnings, err := state.Svc.SaveConfig(cfg)
		if err != nil {
			http.Error(w, err.Error(), http.StatusInternalServerError)
			return
		}
		if warnings == nil {
			warnings = []string{}
		}
		writeJSON(w, http.StatusOK, map[string]any{
			"ok":       true,
			"warnings": warnings,
			"config":   normalizeConfigForJSON(saved),
		})
	}))

	mux.HandleFunc("GET /api/browsers", protected(func(w http.ResponseWriter, r *http.Request) {
		cfg := paths.LoadOrDefault()
		configured := make([]map[string]any, 0, len(cfg.Browsers))
		for _, id := range cfg.SortedBrowserIDs() {
			b := cfg.Browsers[id]
			if b.Args == nil {
				b.Args = []string{}
			}
			configured = append(configured, map[string]any{
				"id":      id,
				"browser": b,
			})
		}
		disc := state.Svc.DiscoverBrowsers()
		discovered := make([]map[string]any, 0, len(disc))
		for _, d := range disc {
			args := d.Args
			if args == nil {
				args = []string{}
			}
			discovered = append(discovered, map[string]any{
				"name":         d.Name,
				"display_name": d.DisplayName,
				"command":      d.Command,
				"suggested": map[string]any{
					"exe":  d.Exe,
					"args": args,
				},
			})
		}
		writeJSON(w, http.StatusOK, map[string]any{
			"configured": configured,
			"discovered": discovered,
		})
	}))

	mux.HandleFunc("POST /api/test", protected(func(w http.ResponseWriter, r *http.Request) {
		var body struct {
			URL string `json:"url"`
		}
		if err := json.NewDecoder(io.LimitReader(r.Body, 1<<20)).Decode(&body); err != nil {
			http.Error(w, err.Error(), http.StatusBadRequest)
			return
		}
		dec, err := state.Svc.TestURL(body.URL)
		if err != nil {
			http.Error(w, err.Error(), http.StatusInternalServerError)
			return
		}
		if dec.Trace == nil {
			dec.Trace = []core.RuleTrace{}
		}
		writeJSON(w, http.StatusOK, dec)
	}))

	mux.HandleFunc("GET /api/events", protected(func(w http.ResponseWriter, r *http.Request) {
		limit := 50
		if raw := r.URL.Query().Get("limit"); raw != "" {
			if n, err := strconv.Atoi(raw); err == nil && n > 0 {
				limit = n
			}
		}
		evs := state.Svc.Events(limit)
		if evs == nil {
			evs = []core.Event{}
		}
		writeJSON(w, http.StatusOK, evs)
	}))

	mux.HandleFunc("GET /api/rules/audit", protected(func(w http.ResponseWriter, r *http.Request) {
		report, err := state.Svc.AuditRules()
		if err != nil {
			http.Error(w, err.Error(), http.StatusInternalServerError)
			return
		}
		writeJSON(w, http.StatusOK, report)
	}))

	mux.HandleFunc("DELETE /api/events", protected(func(w http.ResponseWriter, r *http.Request) {
		if err := state.Svc.ClearEvents(); err != nil {
			writeJSON(w, http.StatusOK, map[string]any{"ok": false, "detail": err.Error()})
			return
		}
		writeJSON(w, http.StatusOK, map[string]any{"ok": true})
	}))

	mux.HandleFunc("POST /api/register", protected(func(w http.ResponseWriter, r *http.Request) {
		detail, err := state.Svc.Register()
		if err != nil {
			writeJSON(w, http.StatusOK, map[string]any{"ok": false, "detail": err.Error()})
			return
		}
		writeJSON(w, http.StatusOK, map[string]any{"ok": true, "detail": detail})
	}))

	mux.HandleFunc("POST /api/unregister", protected(func(w http.ResponseWriter, r *http.Request) {
		detail, err := state.Svc.Unregister()
		if err != nil {
			writeJSON(w, http.StatusOK, map[string]any{"ok": false, "detail": err.Error()})
			return
		}
		writeJSON(w, http.StatusOK, map[string]any{"ok": true, "detail": detail})
	}))

	mux.HandleFunc("POST /api/update/check", protected(func(w http.ResponseWriter, r *http.Request) {
		res := state.Svc.CheckUpdate()
		if state.Hooks.OnUpdateChecked != nil {
			state.Hooks.OnUpdateChecked()
		}
		writeJSON(w, http.StatusOK, map[string]any{"ok": true, "update": res})
	}))

	mux.HandleFunc("POST /api/update/install", protected(func(w http.ResponseWriter, r *http.Request) {
		err := state.Svc.InstallUpdate(state.Hooks.OnUpdateInstalling, state.Hooks.OnUpdateInstallFailed)
		if err != nil {
			writeJSON(w, http.StatusOK, map[string]any{"ok": false, "detail": err.Error()})
			return
		}
		writeJSON(w, http.StatusOK, map[string]any{"ok": true})
	}))

	mux.HandleFunc("POST /api/quit", protected(func(w http.ResponseWriter, r *http.Request) {
		writeJSON(w, http.StatusOK, map[string]any{"ok": true})
		go state.RequestQuit()
	}))

	// Static SPA fallback
	mux.HandleFunc("/", func(w http.ResponseWriter, r *http.Request) {
		serveSPA(w, r, assets)
	})

	var handler http.Handler = mux
	if isDevBuild {
		handler = devCORS(handler)
	}
	return checkHost(handler)
}

func normalizeConfigForJSON(cfg core.Config) core.Config {
	if cfg.Browsers == nil {
		cfg.Browsers = map[string]core.Browser{}
	}
	for id, b := range cfg.Browsers {
		if b.Args == nil {
			b.Args = []string{}
			cfg.Browsers[id] = b
		}
	}
	if cfg.Rules == nil {
		cfg.Rules = []core.Rule{}
	}
	if cfg.RedirectHosts == nil {
		cfg.RedirectHosts = []string{}
	}
	return cfg
}

func serveSPA(w http.ResponseWriter, r *http.Request, assets fs.FS) {
	if assets == nil {
		w.Header().Set("Content-Type", "text/html; charset=utf-8")
		w.WriteHeader(http.StatusOK)
		_, _ = io.WriteString(w, placeholderHTML)
		return
	}
	reqPath := strings.TrimPrefix(path.Clean("/"+r.URL.Path), "/")
	if reqPath == "" {
		reqPath = "index.html"
	}
	if serveAsset(w, assets, reqPath) {
		return
	}
	if serveAsset(w, assets, "index.html") {
		return
	}
	http.Error(w, "portal assets not built; run ./scripts/build.sh", http.StatusNotFound)
}

func serveAsset(w http.ResponseWriter, assets fs.FS, name string) bool {
	data, err := fs.ReadFile(assets, name)
	if err != nil {
		return false
	}
	w.Header().Set("Content-Type", mimeForPath(name))
	_, _ = w.Write(data)
	return true
}

func mimeForPath(name string) string {
	switch strings.ToLower(path.Ext(name)) {
	case ".html", ".htm":
		return "text/html; charset=utf-8"
	case ".js", ".mjs":
		return "text/javascript; charset=utf-8"
	case ".css":
		return "text/css; charset=utf-8"
	case ".json", ".map":
		return "application/json"
	case ".txt":
		return "text/plain; charset=utf-8"
	case ".svg":
		return "image/svg+xml"
	case ".png":
		return "image/png"
	case ".ico":
		return "image/x-icon"
	case ".woff2":
		return "font/woff2"
	case ".webmanifest":
		return "application/manifest+json"
	default:
		return "application/octet-stream"
	}
}

func writeJSON(w http.ResponseWriter, status int, v any) {
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(status)
	_ = json.NewEncoder(w).Encode(v)
}

// IsLocalHostHeader validates the HTTP Host header against localhost literals
// (DNS-rebinding protection).
func IsLocalHostHeader(raw string) bool {
	if raw == "" {
		return false
	}
	var host string
	if strings.HasPrefix(raw, "[") {
		rest := raw[1:]
		addr, tail, ok := strings.Cut(rest, "]")
		if !ok || (tail != "" && !strings.HasPrefix(tail, ":")) {
			return false
		}
		host = addr
	} else if h, _, ok := strings.Cut(raw, ":"); ok {
		host = h
	} else {
		host = raw
	}
	return host == "127.0.0.1" || host == "::1" || strings.EqualFold(host, "localhost")
}

func checkHost(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if !IsLocalHostHeader(r.Host) {
			http.Error(w, "forbidden host", http.StatusForbidden)
			return
		}
		next.ServeHTTP(w, r)
	})
}

func requireAuth(token string, next http.HandlerFunc) http.HandlerFunc {
	expected := []byte(token)
	return func(w http.ResponseWriter, r *http.Request) {
		provided := ""
		if auth := r.Header.Get("Authorization"); strings.HasPrefix(auth, "Bearer ") {
			provided = strings.TrimPrefix(auth, "Bearer ")
		} else if q := r.URL.Query().Get("token"); q != "" {
			provided = q
		}
		if len(provided) == 0 || subtle.ConstantTimeCompare([]byte(provided), expected) != 1 {
			http.Error(w, "unauthorized", http.StatusUnauthorized)
			return
		}
		next(w, r)
	}
}

func devCORS(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		origin := r.Header.Get("Origin")
		if origin == "http://localhost:5173" || origin == "http://127.0.0.1:5173" ||
			origin == "http://localhost:3000" || origin == "http://127.0.0.1:3000" {
			w.Header().Set("Access-Control-Allow-Origin", origin)
			w.Header().Set("Access-Control-Allow-Methods", "GET, POST, PUT, DELETE, OPTIONS")
			w.Header().Set("Access-Control-Allow-Headers", "Authorization, Content-Type")
		}
		if r.Method == http.MethodOptions {
			w.WriteHeader(http.StatusNoContent)
			return
		}
		next.ServeHTTP(w, r)
	})
}

// IsLinkportDaemon probes 127.0.0.1:{port}/api/ping to confirm the listener
// is actually Linkport (never leak our bearer token to an unrelated service).
func IsLinkportDaemon(port uint16) bool {
	return isLinkportDaemonAt(fmt.Sprintf("127.0.0.1:%d", port))
}

func isLinkportDaemonAt(addr string) bool {
	client := &http.Client{Timeout: 500 * time.Millisecond}
	resp, err := client.Get("http://" + addr + "/api/ping")
	if err != nil {
		return false
	}
	defer resp.Body.Close()
	var payload struct {
		OK  bool   `json:"ok"`
		App string `json:"app"`
	}
	if err := json.NewDecoder(io.LimitReader(resp.Body, 4096)).Decode(&payload); err != nil {
		return false
	}
	return payload.OK && payload.App == "linkport"
}

// RequestQuit asks the running daemon on the configured portal port to quit gracefully.
func RequestQuit() (QuitOutcome, error) {
	port := paths.LoadOrDefault().Portal.Port
	if port == 0 {
		port = 14200
	}
	return requestQuitAt(fmt.Sprintf("127.0.0.1:%d", port), paths.TokenPath())
}

func requestQuitAt(addr, tokenPath string) (QuitOutcome, error) {
	// Never send the bearer token to an unrelated service that happens
	// to own the configured port: confirm via /api/ping first.
	if !isLinkportDaemonAt(addr) {
		return QuitNotRunning, nil
	}

	tokBytes, err := os.ReadFile(tokenPath)
	if err != nil {
		return QuitNotRunning, fmt.Errorf("a daemon listens on %s but %s holds no token: %w", addr, tokenPath, err)
	}
	tok := strings.TrimSpace(string(tokBytes))
	req, err := http.NewRequest(http.MethodPost, "http://"+addr+"/api/quit", nil)
	if err != nil {
		return QuitNotRunning, err
	}
	req.Header.Set("Authorization", "Bearer "+tok)
	client := &http.Client{Timeout: 2 * time.Second}
	resp, err := client.Do(req)
	if err != nil {
		return QuitNotRunning, fmt.Errorf("cannot reach the daemon: %w", err)
	}
	_ = resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		return QuitNotRunning, fmt.Errorf("the daemon answered %d to the stop request", resp.StatusCode)
	}

	deadline := time.Now().Add(5 * time.Second)
	for time.Now().Before(deadline) {
		c, dialErr := net.DialTimeout("tcp", addr, 100*time.Millisecond)
		if dialErr != nil {
			return QuitStopped, nil
		}
		_ = c.Close()
		time.Sleep(50 * time.Millisecond)
	}
	return QuitNotRunning, fmt.Errorf("the daemon on %s is still listening 5s after the stop request", addr)
}

// OpenPortalURL opens the tokenized portal URL in a real browser (through the
// rule engine first, falling back to configured/discovered/system browser so
// it works even when Linkport is the system default browser).
func OpenPortalURL(port uint16, token string) {
	rawURL := fmt.Sprintf("http://127.0.0.1:%d/?token=%s", port, token)
	cfg := paths.LoadOrDefault()

	if !paths.IsPaused() {
		dec := core.Evaluate(cfg, rawURL)
		var launched bool
		switch dec.Outcome.Type {
		case core.OutcomeRuleMatched:
			launched = open.LaunchBrowser(cfg, dec.Outcome.Target, rawURL, dec.Outcome.Incognito) == nil
		case core.OutcomeDefault:
			launched = open.LaunchBrowser(cfg, dec.Outcome.Target, rawURL, false) == nil
		}
		if launched {
			return
		}
	}

	if b, ok := fallbackPortalBrowser(cfg); ok {
		if _, err := core.Launch(b, rawURL, false); err == nil {
			return
		}
	}
	openInSystemBrowser(rawURL)
}

func fallbackPortalBrowser(cfg core.Config) (core.Browser, bool) {
	if cfg.DefaultBrowser != "" {
		if b, ok := cfg.Browsers[cfg.DefaultBrowser]; ok {
			return b, true
		}
	}
	if ids := cfg.SortedBrowserIDs(); len(ids) > 0 {
		return cfg.Browsers[ids[0]], true
	}
	if disc := win.DiscoverBrowsers(); len(disc) > 0 {
		exe, args := core.ParseCommandTemplate(disc[0].Command)
		return core.Browser{
			DisplayName: disc[0].DisplayName,
			Exe:         exe,
			Args:        args,
		}, true
	}
	return core.Browser{}, false
}

// CheckUpdateAndNotify runs an update check, stores the result, and notifies hooks.
func (s *ServerState) CheckUpdateAndNotify() update.CheckResult {
	res := s.Svc.CheckUpdate()
	if s.Hooks.OnUpdateChecked != nil {
		s.Hooks.OnUpdateChecked()
	}
	return res
}

const placeholderHTML = `<!doctype html>
<html><head><meta charset="utf-8"><title>Linkport</title></head>
<body style="font-family: system-ui, sans-serif; padding: 3rem; max-width: 40rem;">
<h1>Linkport portal (dev mode)</h1>
<p>Static portal assets are not embedded in this build. Run
<code>cd frontend && npm run dev</code> (http://localhost:5173) or build a
release with <code>./scripts/build.sh</code>.</p>
</body></html>`
