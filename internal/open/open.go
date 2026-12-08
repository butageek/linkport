package open

import (
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"runtime"
	"strings"

	"github.com/butageek/linkport/internal/core"
	"github.com/butageek/linkport/internal/paths"
	"github.com/butageek/linkport/internal/redirect"
	"github.com/butageek/linkport/internal/win"
)

// OpenURL routes rawURL according to config.toml and paused.flag, launches the
// target browser, and appends an event to events.jsonl (best-effort).
// Completely daemon-independent so links keep working when the UI is closed.
func OpenURL(rawURL string) error {
	cfg, err := paths.LoadConfig()
	if err != nil {
		msg := fmt.Sprintf("failed to load %s: %v", paths.ConfigPath(), err)
		ev := core.NewEvent(rawURL, "", core.Outcome{Type: core.OutcomeNoMatch})
		ev.Error = msg
		_ = core.AppendEvent(paths.EventsPath(), ev)
		return errors.New(msg)
	}

	var (
		outcome   core.Outcome
		host      string
		opened    string
		originURL string
		runErr    error
	)

	if paths.IsPaused() {
		d := core.Evaluate(cfg, rawURL)
		opened = d.URL
		host = d.Host
		if cfg.DefaultBrowser != "" {
			if _, ok := cfg.Browsers[cfg.DefaultBrowser]; ok {
				outcome = core.Outcome{Type: core.OutcomeDefault, Target: cfg.DefaultBrowser}
				runErr = LaunchBrowser(cfg, cfg.DefaultBrowser, opened, false)
			}
		}
		if outcome.Type == "" {
			outcome = core.Outcome{Type: core.OutcomeNoMatch}
			runErr = errors.New("routing is paused but no default browser is configured")
		}
	} else {
		decision := Decide(cfg, rawURL)
		opened = decision.URL
		if decision.ResolvedURL != "" {
			opened = decision.ResolvedURL
			originURL = rawURL
		}
		host = decision.Host
		outcome = decision.Outcome
		switch decision.Outcome.Type {
		case core.OutcomeRuleMatched:
			runErr = LaunchBrowser(cfg, decision.Outcome.Target, opened, decision.Outcome.Incognito)
		case core.OutcomeDefault:
			runErr = LaunchBrowser(cfg, decision.Outcome.Target, opened, false)
		case core.OutcomeBlocked:
			runErr = nil
		case core.OutcomeResolve:
			runErr = errors.New("redirect was not resolved to a terminal outcome")
		default:
			runErr = errors.New("no rule matched and no default browser is configured")
		}
	}

	ev := core.NewEvent(opened, host, outcome)
	ev.OriginURL = originURL
	if runErr != nil {
		ev.Error = runErr.Error()
	}
	_ = core.AppendEvent(paths.EventsPath(), ev)
	return runErr
}

// Decide evaluates rules and follows redirects for links marked as wrappers
// (a rule targeting "resolve" or legacy redirect_hosts on unmatched links).
// Always returns a terminal outcome (never OutcomeResolve).
func Decide(cfg core.Config, rawURL string) core.Decision {
	decision := core.Evaluate(cfg, rawURL)
	if shouldResolveRedirects(cfg, decision) {
		finalURL := redirect.Resolve(decision.URL)
		if finalURL != "" {
			redirected := core.Evaluate(cfg, finalURL)
			if redirected.Outcome.Type == core.OutcomeResolve {
				redirected.Outcome = core.DefaultOutcome(cfg)
			}
			redirected.URL = decision.URL
			redirected.ResolvedURL = finalURL
			decision = redirected
		} else {
			decision.Outcome = core.DefaultOutcome(cfg)
		}
	}
	return decision
}

func shouldResolveRedirects(cfg core.Config, d core.Decision) bool {
	switch d.Outcome.Type {
	case core.OutcomeResolve:
		return true
	case core.OutcomeDefault, core.OutcomeNoMatch:
		if d.Host == "" {
			return false
		}
		for _, p := range cfg.RedirectHosts {
			if core.HostPatternMatches(p, d.Host) {
				return true
			}
		}
		return false
	default:
		return false
	}
}

// LaunchBrowser launches the named browser from cfg with rawURL.
func LaunchBrowser(cfg core.Config, target, rawURL string, incognito bool) error {
	b, ok := cfg.Browsers[target]
	if !ok {
		return fmt.Errorf("browser %q is not configured", target)
	}
	if _, err := core.Launch(b, rawURL, incognito); err != nil {
		return fmt.Errorf("failed to launch %q: %w", b.Exe, err)
	}
	return nil
}

// TestURL prints the pretty-printed JSON decision trace for rawURL.
func TestURL(rawURL string) error {
	cfg := paths.LoadOrDefault()
	decision := Decide(cfg, rawURL)
	data, err := json.MarshalIndent(decision, "", "  ")
	if err != nil {
		return err
	}
	fmt.Println(string(data))
	return nil
}

// ListBrowsers prints configured and registry-discovered browsers.
func ListBrowsers() error {
	cfg := paths.LoadOrDefault()
	if len(cfg.Browsers) == 0 {
		fmt.Println("no browsers configured — launch Linkport to add browsers")
	} else {
		fmt.Println("configured:")
		for _, id := range cfg.SortedBrowserIDs() {
			b := cfg.Browsers[id]
			fmt.Printf("  %-16s %s -> %s\n", id, b.DisplayName, b.Exe)
		}
	}
	discovered := win.DiscoverBrowsers()
	if len(discovered) > 0 {
		fmt.Println("discovered on this system:")
		for _, d := range discovered {
			fmt.Printf("  %-24s %s\n", d.DisplayName, d.Command)
		}
	}
	if cfg.DefaultBrowser != "" {
		fmt.Printf("default: %s\n", cfg.DefaultBrowser)
	} else if len(cfg.Browsers) > 0 {
		fmt.Println("default: (none set)")
	}
	return nil
}

// MainBinaryPath resolves the windowless main binary (linkport.exe on Windows),
// either this executable or its side-by-side sibling.
func MainBinaryPath() string {
	exe, err := os.Executable()
	if err != nil {
		return ""
	}
	name := "linkport"
	if runtime.GOOS == "windows" {
		name = "linkport.exe"
	}
	if strings.EqualFold(filepath.Base(exe), name) {
		return exe
	}
	sibling := filepath.Join(filepath.Dir(exe), name)
	if _, err := os.Stat(sibling); err == nil {
		return sibling
	}
	return ""
}

// DefaultHandlerCommand returns the shell open command registered with Windows.
func DefaultHandlerCommand() string {
	if main := MainBinaryPath(); main != "" {
		return fmt.Sprintf(`"%s" "%%1"`, main)
	}
	if exe, err := os.Executable(); err == nil {
		return fmt.Sprintf(`"%s" open "%%1"`, exe)
	}
	return ""
}

// AutoStartCommand returns the login auto-start command (windowless linkport.exe serve).
func AutoStartCommand() string {
	exe := MainBinaryPath()
	if exe == "" {
		exe, _ = os.Executable()
	}
	if exe == "" {
		return ""
	}
	return fmt.Sprintf(`"%s" serve`, exe)
}

// HealWindowsRegistration repairs moved/stale HKCU handler and Run values in place
// (preserving UserChoice). Returns true if any entry was repaired.
func HealWindowsRegistration() bool {
	if runtime.GOOS != "windows" {
		return false
	}
	repaired := false
	handler := DefaultHandlerCommand()
	if win.IsRegistered() && handler != "" {
		currentExe, _ := core.ParseCommandTemplate(handler)
		regCmd := win.RegisteredHandler()
		stale := true
		if regCmd != "" {
			regExe, _ := core.ParseCommandTemplate(regCmd)
			stale = !win.SameWindowsPath(regExe, currentExe)
		}
		if stale {
			if err := win.RepairHandler(handler); err != nil {
				fmt.Fprintf(os.Stderr, "linkport: %v — re-register via Settings\n", err)
			} else {
				repaired = true
				fmt.Printf("linkport: registered handler updated to %s\n", handler)
			}
		}
	}
	if autoCmd := AutoStartCommand(); autoCmd != "" {
		if ok, err := win.RepairStaleAutoStart(autoCmd); err != nil {
			fmt.Fprintf(os.Stderr, "linkport: auto-start repair: %v\n", err)
		} else if ok {
			repaired = true
			fmt.Println("linkport: repaired stale login auto-start entry")
		}
	}
	return repaired
}
