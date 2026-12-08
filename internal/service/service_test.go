package service

import (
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
