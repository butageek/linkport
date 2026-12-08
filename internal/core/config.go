package core

import (
	"bytes"
	"fmt"
	"os"
	"path/filepath"
	"regexp"
	"sort"
	"strings"
	"sync/atomic"

	"github.com/BurntSushi/toml"
	"github.com/bmatcuk/doublestar/v4"
)

const (
	ConfigVersion uint32 = 1

	// TargetBlock swallows the URL without opening any browser.
	TargetBlock = "block"

	// TargetResolve follows HTTP redirects and re-evaluates rules on the final destination.
	TargetResolve = "resolve"
)

// PortalConfig is retained for backward compatibility with v0.5.x config.toml files.
type PortalConfig struct {
	Port uint16 `toml:"port" json:"port"`
}

// Browser defines an executable and argument templates for launching URLs.
type Browser struct {
	DisplayName   string   `toml:"display_name" json:"display_name"`
	Exe           string   `toml:"exe" json:"exe"`
	Args          []string `toml:"args" json:"args"`
	IncognitoArgs []string `toml:"incognito_args,omitempty" json:"incognito_args,omitempty"`
}

// ResolvedArgs substitutes {url} in the selected template, or appends the URL
// if no argument contains {url}.
func (b Browser) ResolvedArgs(rawURL string, incognito bool) []string {
	tpl := b.Args
	if incognito && len(b.IncognitoArgs) > 0 {
		tpl = b.IncognitoArgs
	}
	out := make([]string, 0, len(tpl)+1)
	hasPlaceholder := false
	for _, a := range tpl {
		if strings.Contains(a, "{url}") {
			hasPlaceholder = true
		}
		out = append(out, strings.ReplaceAll(a, "{url}", rawURL))
	}
	if !hasPlaceholder {
		out = append(out, rawURL)
	}
	return out
}

// Rule matches URLs (all specified matchers ANDed) and chooses a target.
type Rule struct {
	Name        string `toml:"name" json:"name"`
	Enabled     bool   `toml:"enabled" json:"enabled"`
	HostGlob    string `toml:"host_glob,omitempty" json:"host_glob,omitempty"`
	URLContains string `toml:"url_contains,omitempty" json:"url_contains,omitempty"`
	URLRegex    string `toml:"url_regex,omitempty" json:"url_regex,omitempty"`
	Scheme      string `toml:"scheme,omitempty" json:"scheme,omitempty"`
	Target      string `toml:"target" json:"target"`
	Incognito   bool   `toml:"incognito" json:"incognito"`
}

// Config is the root configuration persisted at %APPDATA%\linkport\config.toml.
type Config struct {
	Version        uint32             `toml:"version" json:"version"`
	Portal         PortalConfig       `toml:"portal" json:"portal"`
	DefaultBrowser string             `toml:"default_browser,omitempty" json:"default_browser,omitempty"`
	Browsers       map[string]Browser `toml:"browsers" json:"browsers"`
	Rules          []Rule             `toml:"rules" json:"rules"`
	RedirectHosts  []string           `toml:"redirect_hosts,omitempty" json:"redirect_hosts,omitempty"`
	CheckUpdates   bool               `toml:"check_updates" json:"check_updates"`
}

// DefaultConfig returns a valid empty configuration with defaults applied.
func DefaultConfig() Config {
	return Config{
		Version:      ConfigVersion,
		Portal:       PortalConfig{Port: 14200},
		Browsers:     map[string]Browser{},
		Rules:        []Rule{},
		CheckUpdates: true,
	}
}

// Clone returns a deep copy of Config safe to mutate.
func (c Config) Clone() Config {
	out := c
	out.Browsers = make(map[string]Browser, len(c.Browsers))
	for k, b := range c.Browsers {
		bc := b
		if b.Args != nil {
			bc.Args = append([]string(nil), b.Args...)
		}
		if b.IncognitoArgs != nil {
			bc.IncognitoArgs = append([]string(nil), b.IncognitoArgs...)
		}
		out.Browsers[k] = bc
	}
	out.Rules = append([]Rule(nil), c.Rules...)
	if c.RedirectHosts != nil {
		out.RedirectHosts = append([]string(nil), c.RedirectHosts...)
	}
	return out
}

// SortedBrowserIDs returns configured browser IDs in deterministic sorted order.
func (c Config) SortedBrowserIDs() []string {
	ids := make([]string, 0, len(c.Browsers))
	for id := range c.Browsers {
		ids = append(ids, id)
	}
	sort.Strings(ids)
	return ids
}

// raw TOML decode types preserve field-level defaults when keys are omitted
// (e.g., Rule.enabled defaults to true, Config.check_updates defaults to true).
type rawPortalConfig struct {
	Port *uint16 `toml:"port"`
}

type rawRule struct {
	Name        string `toml:"name"`
	Enabled     *bool  `toml:"enabled"`
	HostGlob    string `toml:"host_glob"`
	URLContains string `toml:"url_contains"`
	URLRegex    string `toml:"url_regex"`
	Scheme      string `toml:"scheme"`
	Target      string `toml:"target"`
	Incognito   bool   `toml:"incognito"`
}

type rawConfig struct {
	Version        *uint32            `toml:"version"`
	Portal         *rawPortalConfig   `toml:"portal"`
	DefaultBrowser string             `toml:"default_browser"`
	Browsers       map[string]Browser `toml:"browsers"`
	Rules          []rawRule          `toml:"rules"`
	RedirectHosts  []string           `toml:"redirect_hosts"`
	CheckUpdates   *bool              `toml:"check_updates"`
}

// ParseConfigTOML parses a TOML string into a Config with defaults applied.
func ParseConfigTOML(raw string) (Config, error) {
	var rc rawConfig
	if _, err := toml.Decode(raw, &rc); err != nil {
		return Config{}, fmt.Errorf("toml parse error: %w", err)
	}
	cfg := DefaultConfig()
	if rc.Version != nil {
		cfg.Version = *rc.Version
	}
	if rc.Portal != nil && rc.Portal.Port != nil {
		cfg.Portal.Port = *rc.Portal.Port
	}
	cfg.DefaultBrowser = rc.DefaultBrowser
	if rc.Browsers != nil {
		for k, b := range rc.Browsers {
			if b.Args == nil {
				b.Args = []string{}
			}
			cfg.Browsers[k] = b
		}
	}
	if len(rc.Rules) > 0 {
		cfg.Rules = make([]Rule, 0, len(rc.Rules))
		for _, rr := range rc.Rules {
			enabled := true
			if rr.Enabled != nil {
				enabled = *rr.Enabled
			}
			cfg.Rules = append(cfg.Rules, Rule{
				Name:        rr.Name,
				Enabled:     enabled,
				HostGlob:    rr.HostGlob,
				URLContains: rr.URLContains,
				URLRegex:    rr.URLRegex,
				Scheme:      rr.Scheme,
				Target:      rr.Target,
				Incognito:   rr.Incognito,
			})
		}
	}
	if len(rc.RedirectHosts) > 0 {
		cfg.RedirectHosts = append([]string(nil), rc.RedirectHosts...)
	}
	if rc.CheckUpdates != nil {
		cfg.CheckUpdates = *rc.CheckUpdates
	}
	return cfg, nil
}

// LoadConfig reads and parses config.toml from disk.
func LoadConfig(path string) (Config, error) {
	data, err := os.ReadFile(path)
	if err != nil {
		return Config{}, err
	}
	return ParseConfigTOML(string(data))
}

var saveCounter atomic.Uint64

// SaveConfig writes cfg atomically (unique temp file + atomic replace).
func SaveConfig(path string, cfg Config) error {
	dir := filepath.Dir(path)
	if err := os.MkdirAll(dir, 0o755); err != nil {
		return err
	}
	var buf bytes.Buffer
	enc := toml.NewEncoder(&buf)
	enc.Indent = ""
	if err := enc.Encode(cfg); err != nil {
		return fmt.Errorf("toml encode error: %w", err)
	}
	n := saveCounter.Add(1)
	base := filepath.Base(path)
	if base == "" || base == "." {
		base = "config.toml"
	}
	tmp := filepath.Join(dir, fmt.Sprintf(".%s.%d.%d.tmp", base, os.Getpid(), n))
	if err := os.WriteFile(tmp, buf.Bytes(), 0o644); err != nil {
		return err
	}
	if err := replaceFile(tmp, path, true); err != nil {
		_ = os.Remove(tmp)
		return err
	}
	return nil
}

// ValidateConfig returns human-readable warnings that do not prevent saving.
func ValidateConfig(cfg Config) []string {
	var warnings []string

	if cfg.Version != ConfigVersion {
		warnings = append(warnings, fmt.Sprintf("config version is %d, expected %d", cfg.Version, ConfigVersion))
	}
	for i, rule := range cfg.Rules {
		if rule.Target != TargetBlock && rule.Target != TargetResolve {
			if _, ok := cfg.Browsers[rule.Target]; !ok {
				warnings = append(warnings, fmt.Sprintf("rule[%d] %q targets unknown browser %q", i, rule.Name, rule.Target))
			}
		}
		if rule.HostGlob != "" {
			if !doublestar.ValidatePattern(rule.HostGlob) {
				warnings = append(warnings, fmt.Sprintf("rule %q has invalid host_glob %q", rule.Name, rule.HostGlob))
			}
		}
		if rule.URLRegex != "" {
			if _, err := regexp.Compile(rule.URLRegex); err != nil {
				warnings = append(warnings, fmt.Sprintf("rule %q has invalid url_regex %q", rule.Name, rule.URLRegex))
			}
		}
		if rule.HostGlob == "" && rule.URLContains == "" && rule.URLRegex == "" && rule.Scheme == "" {
			warnings = append(warnings, fmt.Sprintf("rule %q has no matcher and will match every URL", rule.Name))
		}
	}
	if cfg.DefaultBrowser != "" {
		if _, ok := cfg.Browsers[cfg.DefaultBrowser]; !ok {
			warnings = append(warnings, fmt.Sprintf("default_browser %q is not defined in [browsers]", cfg.DefaultBrowser))
		}
	}
	if cfg.Portal.Port < 1024 {
		warnings = append(warnings, fmt.Sprintf("portal.port %d is below 1024 and may fail to bind", cfg.Portal.Port))
	}
	for _, id := range cfg.SortedBrowserIDs() {
		b := cfg.Browsers[id]
		if id == TargetBlock || id == TargetResolve {
			warnings = append(warnings, fmt.Sprintf("browser id %q conflicts with reserved rule target %q", id, id))
		}
		if strings.TrimSpace(b.Exe) == "" {
			warnings = append(warnings, fmt.Sprintf("browser %q has an empty executable path", id))
		}
	}
	for _, host := range cfg.RedirectHosts {
		if !doublestar.ValidatePattern(host) {
			warnings = append(warnings, fmt.Sprintf("redirect_hosts entry %q is invalid", host))
		}
	}
	if len(cfg.Browsers) == 0 {
		warnings = append(warnings, "no browsers configured; add one on the Browsers page")
	}
	return warnings
}
