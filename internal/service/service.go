package service

import (
	"errors"
	"fmt"
	"os"
	"sync"

	"github.com/butageek/linkport/internal/core"
	"github.com/butageek/linkport/internal/open"
	"github.com/butageek/linkport/internal/paths"
	"github.com/butageek/linkport/internal/update"
	"github.com/butageek/linkport/internal/version"
	"github.com/butageek/linkport/internal/win"
)

// Status snapshots daemon, registration, config, and update state.
type Status struct {
	Version        string              `json:"version"`
	Registered     bool                `json:"registered"`
	HandlerOK      bool                `json:"handler_ok"`
	Paused         bool                `json:"paused"`
	AutoStart      bool                `json:"autostart"`
	ConfigPath     string              `json:"config_path"`
	PortalURL      string              `json:"portal_url"`
	DefaultBrowser string              `json:"default_browser,omitempty"`
	RulesCount     int                 `json:"rules_count"`
	BrowsersCount  int                 `json:"browsers_count"`
	Update         *update.CheckResult `json:"update,omitempty"`
	Installing     bool                `json:"installing"`
}

// DiscoveredEntry pairs a Windows registry browser with parsed launch args.
type DiscoveredEntry struct {
	Name        string
	DisplayName string
	Command     string
	Exe         string
	Args        []string
}

// Service is the framework-free application controller used by the desktop UI.
type Service struct {
	mu           sync.Mutex
	configMu     sync.Mutex
	latestUpdate *update.CheckResult
}

func New() *Service {
	return &Service{}
}

func (s *Service) SnapshotUpdate() *update.CheckResult {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.latestUpdate == nil {
		return nil
	}
	cp := *s.latestUpdate
	return &cp
}

func (s *Service) StoreUpdate(res update.CheckResult) {
	s.mu.Lock()
	defer s.mu.Unlock()
	cp := res
	s.latestUpdate = &cp
}

func (s *Service) Status(portalURL string) Status {
	cfg := paths.LoadOrDefault()
	return Status{
		Version:        version.Version,
		Registered:     win.IsRegistered(),
		HandlerOK:      win.HandlerOK(),
		Paused:         paths.IsPaused(),
		AutoStart:      win.IsAutoStartEnabled(),
		ConfigPath:     paths.ConfigPath(),
		PortalURL:      portalURL,
		DefaultBrowser: cfg.DefaultBrowser,
		RulesCount:     len(cfg.Rules),
		BrowsersCount:  len(cfg.Browsers),
		Update:         s.SnapshotUpdate(),
		Installing:     update.IsInstalling(),
	}
}

func (s *Service) GetConfig() (core.Config, error) {
	s.configMu.Lock()
	defer s.configMu.Unlock()
	return paths.LoadConfig()
}

// SaveConfig normalizes default_browser, validates, and atomically persists config.toml.
func (s *Service) SaveConfig(cfg core.Config) (core.Config, []string, error) {
	// Serialize writers: concurrent PUTs must not finish out of order
	// and silently overwrite a newer config with a stale one.
	s.configMu.Lock()
	defer s.configMu.Unlock()
	cfg.DefaultBrowser = ResolveDefault(cfg, win.SystemDefaultExe())
	warnings := core.ValidateConfig(cfg)
	if err := core.SaveConfig(paths.ConfigPath(), cfg); err != nil {
		return cfg, warnings, err
	}
	return cfg, warnings, nil
}

// ResolveDefault keeps a valid choice, else adopts the system default browser
// when present in cfg.Browsers, else the first browser in sorted ID order.
func ResolveDefault(cfg core.Config, systemDefaultExe string) string {
	if cfg.DefaultBrowser != "" {
		if _, ok := cfg.Browsers[cfg.DefaultBrowser]; ok {
			return cfg.DefaultBrowser
		}
	}
	ids := cfg.SortedBrowserIDs()
	if systemDefaultExe != "" {
		for _, id := range ids {
			if win.SameWindowsPath(cfg.Browsers[id].Exe, systemDefaultExe) {
				return id
			}
		}
	}
	if len(ids) > 0 {
		return ids[0]
	}
	return ""
}

func (s *Service) DiscoverBrowsers() []DiscoveredEntry {
	discovered := win.DiscoverBrowsers()
	out := make([]DiscoveredEntry, 0, len(discovered))
	for _, d := range discovered {
		exe, args := core.ParseCommandTemplate(d.Command)
		out = append(out, DiscoveredEntry{
			Name:        d.Name,
			DisplayName: d.DisplayName,
			Command:     d.Command,
			Exe:         exe,
			Args:        args,
		})
	}
	return out
}

func (s *Service) TestURL(rawURL string) (core.Decision, error) {
	cfg, err := paths.LoadConfig()
	if err != nil {
		return core.Decision{}, err
	}
	return open.Decide(cfg, rawURL), nil
}

func (s *Service) Events(limit int) []core.Event {
	if limit <= 0 {
		limit = 50
	}
	if limit > 500 {
		limit = 500
	}
	return core.ReadRecentEvents(paths.EventsPath(), limit)
}

func (s *Service) AuditRules() (core.RuleAuditReport, error) {
	cfg, err := paths.LoadConfig()
	if err != nil {
		return core.RuleAuditReport{}, err
	}
	return core.AuditRules(cfg), nil
}

func (s *Service) ClearEvents() error {
	if err := os.Remove(paths.EventsPath()); err != nil && !errors.Is(err, os.ErrNotExist) {
		return err
	}
	return nil
}

func (s *Service) Register() (string, error) {
	handler := open.DefaultHandlerCommand()
	if err := win.Register(handler); err != nil {
		return "", err
	}
	return fmt.Sprintf(
		"Registered with handler: %s. Now set Linkport as the default for HTTP/HTTPS in Windows Settings > Apps > Default apps > Linkport.",
		handler,
	), nil
}

func (s *Service) Unregister() (string, error) {
	if err := win.Unregister(); err != nil {
		return "", err
	}
	return "Unregistered.", nil
}

func (s *Service) ToggleAutoStart() (bool, error) {
	want := !win.IsAutoStartEnabled()
	if want {
		if err := win.EnableAutoStart(open.AutoStartCommand()); err != nil {
			return win.IsAutoStartEnabled(), err
		}
	} else {
		if err := win.DisableAutoStart(); err != nil {
			return win.IsAutoStartEnabled(), err
		}
	}
	return want, nil
}

func (s *Service) TogglePause() (bool, error) {
	want := !paths.IsPaused()
	if err := paths.SetPaused(want); err != nil {
		return paths.IsPaused(), err
	}
	return want, nil
}

func (s *Service) CheckUpdate() update.CheckResult {
	res := update.Check()
	s.StoreUpdate(res)
	return res
}

func (s *Service) InstallUpdate(onStart, onFailed func()) error {
	return update.InstallInBackground(s.SnapshotUpdate(), onStart, onFailed)
}
