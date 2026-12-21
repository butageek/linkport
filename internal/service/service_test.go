package service

import (
	"fmt"
	"sync"
	"testing"

	"github.com/butageek/linkport/internal/core"
	"github.com/butageek/linkport/internal/win"
)

func makeBrowsers(ids ...string) map[string]core.Browser {
	m := make(map[string]core.Browser, len(ids))
	for _, id := range ids {
		m[id] = core.Browser{
			DisplayName: id,
			Exe:         `C:\Apps\` + id + `.exe`,
			Args:        []string{"{url}"},
		}
	}
	return m
}

func TestConcurrentSaveConfig(t *testing.T) {
	configHome := t.TempDir()
	t.Setenv("XDG_CONFIG_HOME", configHome)
	t.Setenv("APPDATA", configHome)

	svc := New()
	const n = 24
	var wg sync.WaitGroup
	errs := make(chan error, n)
	for i := range n {
		wg.Add(1)
		go func(i int) {
			defer wg.Done()
			cfg := core.DefaultConfig()
			cfg.Browsers = makeBrowsers("ff")
			cfg.DefaultBrowser = "ff"
			cfg.Rules = []core.Rule{{
				Name:     fmt.Sprintf("rule-%d", i),
				Enabled:  true,
				HostGlob: "example.com",
				Target:   "ff",
			}}
			if _, _, err := svc.SaveConfig(cfg); err != nil {
				errs <- err
				return
			}
			// Concurrent reads must never observe a torn config.
			if _, err := svc.GetConfig(); err != nil {
				errs <- err
			}
		}(i)
	}
	wg.Wait()
	close(errs)
	for err := range errs {
		t.Fatalf("concurrent SaveConfig/GetConfig: %v", err)
	}
	cfg, err := svc.GetConfig()
	if err != nil {
		t.Fatalf("GetConfig after concurrent saves: %v", err)
	}
	if len(cfg.Rules) != 1 {
		t.Fatalf("expected exactly 1 rule in final config, got %+v", cfg.Rules)
	}
	var ok bool
	for i := range n {
		if cfg.Rules[0].Name == fmt.Sprintf("rule-%d", i) {
			ok = true
			break
		}
	}
	if !ok {
		t.Fatalf("final config rule %q is not one of the submitted configs (torn/lost write)", cfg.Rules[0].Name)
	}
}

func TestResolveDefault(t *testing.T) {
	cfg := core.DefaultConfig()
	cfg.Browsers = makeBrowsers("brave", "chrome")
	cfg.DefaultBrowser = "chrome"
	if got := ResolveDefault(cfg, ""); got != "chrome" {
		t.Fatalf("got %q, want chrome", got)
	}

	// Ghost or missing default falls back to system default if matched, else first sorted.
	cfg.DefaultBrowser = "ghost"
	if got := ResolveDefault(cfg, `c:/apps/CHROME.EXE `); got != "chrome" {
		t.Fatalf("got %q, want chrome via system default", got)
	}
	if got := ResolveDefault(cfg, ""); got != "brave" {
		t.Fatalf("got %q, want brave", got)
	}

	cfg.DefaultBrowser = ""
	if got := ResolveDefault(cfg, ""); got != "brave" {
		t.Fatalf("got %q, want brave", got)
	}

	empty := core.DefaultConfig()
	if got := ResolveDefault(empty, ""); got != "" {
		t.Fatalf("got %q, want empty", got)
	}

	if !win.SameWindowsPath(`C:\Program Files\Google\Chrome\Application\chrome.exe`, `c:/program files/google/chrome/application/CHROME.exe `) {
		t.Fatal("expected SameWindowsPath match")
	}
	if win.SameWindowsPath(`C:\a\chrome.exe`, `C:\a\msedge.exe`) {
		t.Fatal("expected SameWindowsPath mismatch")
	}
}
