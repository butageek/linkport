package core

import (
	"fmt"
	"net/url"
	"regexp"
	"strconv"
	"strings"

	"github.com/bmatcuk/doublestar/v4"
)

// OutcomeType discriminates Outcome in JSON (matches Rust serde snake_case tags).
type OutcomeType string

const (
	OutcomeRuleMatched OutcomeType = "rule_matched"
	OutcomeDefault     OutcomeType = "default"
	OutcomeBlocked     OutcomeType = "blocked"
	OutcomeResolve     OutcomeType = "resolve"
	OutcomeNoMatch     OutcomeType = "no_match"
)

// Outcome is what the rule engine decided to do with a URL.
type Outcome struct {
	Type      OutcomeType `json:"type"`
	Rule      string      `json:"rule,omitempty"`
	Target    string      `json:"target,omitempty"`
	Incognito bool        `json:"incognito,omitempty"`
}

// RuleTrace explains why a single rule did or did not match.
type RuleTrace struct {
	Name    string `json:"name"`
	Matched bool   `json:"matched"`
	Reason  string `json:"reason"`
}

// Decision is the complete rule-engine evaluation output for a URL.
type Decision struct {
	URL         string      `json:"url"`
	Host        string      `json:"host,omitempty"`
	Scheme      string      `json:"scheme,omitempty"`
	Outcome     Outcome     `json:"outcome"`
	Trace       []RuleTrace `json:"trace"`
	ResolvedURL string      `json:"resolved_url,omitempty"`
}

// looksLikeHostPort returns true when a scheme-less input looks like
// host:port[/...] rather than a real non-authority URI scheme like mailto:.
func looksLikeHostPort(raw string) bool {
	host, rest, ok := strings.Cut(raw, ":")
	if !ok || host == "" {
		return false
	}
	if strings.ContainsAny(host, "/?# \t") {
		return false
	}
	if !strings.Contains(host, ".") && !strings.EqualFold(host, "localhost") {
		return false
	}
	portEnd := 0
	for portEnd < len(rest) && rest[portEnd] >= '0' && rest[portEnd] <= '9' {
		portEnd++
	}
	if portEnd == 0 || portEnd > 5 {
		return false
	}
	p, err := strconv.Atoi(rest[:portEnd])
	if err != nil || p <= 0 || p > 65535 {
		return false
	}
	if portEnd < len(rest) {
		switch rest[portEnd] {
		case '/', '?', '#':
		default:
			return false
		}
	}
	return true
}

func normalizeURL(rawURL string) (string, *url.URL) {
	raw := strings.TrimSpace(rawURL)
	if raw == "" {
		return "", nil
	}
	if strings.Contains(raw, "://") {
		u, err := url.Parse(raw)
		if err != nil {
			return raw, nil
		}
		return raw, u
	}
	if looksLikeHostPort(raw) {
		prefixed := "https://" + raw
		if u, err := url.Parse(prefixed); err == nil && u.Hostname() != "" {
			return prefixed, u
		}
	}
	// Preserve genuine non-authority schemes (mailto:, tel:, about:).
	if u, err := url.Parse(raw); err == nil && u.Scheme != "" {
		return raw, u
	}
	// Scheme-less input ("www.example.com") assumes https:// like a browser address bar.
	prefixed := "https://" + raw
	if u, err := url.Parse(prefixed); err == nil && u.Hostname() != "" {
		return prefixed, u
	}
	return raw, nil
}

// Evaluate runs ordered rules against rawURL; first match wins.
func Evaluate(cfg Config, rawURL string) Decision {
	normalized, parsed := normalizeURL(rawURL)
	var host, scheme string
	if parsed != nil {
		host = strings.ToLower(parsed.Hostname())
		scheme = strings.ToLower(parsed.Scheme)
	}

	trace := make([]RuleTrace, 0, len(cfg.Rules))
	for _, rule := range cfg.Rules {
		if !rule.Enabled {
			trace = append(trace, RuleTrace{Name: rule.Name, Matched: false, Reason: "disabled"})
			continue
		}
		if matched, reason := matchesRule(rule, normalized, host, scheme); matched {
			trace = append(trace, RuleTrace{Name: rule.Name, Matched: true, Reason: "matched"})
			var outcome Outcome
			switch rule.Target {
			case TargetBlock:
				outcome = Outcome{Type: OutcomeBlocked, Rule: rule.Name}
			case TargetResolve:
				outcome = Outcome{Type: OutcomeResolve, Rule: rule.Name}
			default:
				outcome = Outcome{
					Type:      OutcomeRuleMatched,
					Rule:      rule.Name,
					Target:    rule.Target,
					Incognito: rule.Incognito,
				}
			}
			return Decision{
				URL:     normalized,
				Host:    host,
				Scheme:  scheme,
				Outcome: outcome,
				Trace:   trace,
			}
		} else {
			trace = append(trace, RuleTrace{Name: rule.Name, Matched: false, Reason: reason})
		}
	}

	return Decision{
		URL:     normalized,
		Host:    host,
		Scheme:  scheme,
		Outcome: DefaultOutcome(cfg),
		Trace:   trace,
	}
}

// DefaultOutcome returns the fallback outcome when no rule matches.
func DefaultOutcome(cfg Config) Outcome {
	if cfg.DefaultBrowser != "" {
		if _, ok := cfg.Browsers[cfg.DefaultBrowser]; ok {
			return Outcome{Type: OutcomeDefault, Target: cfg.DefaultBrowser}
		}
	}
	return Outcome{Type: OutcomeNoMatch}
}

// HostPatternMatches performs cookie-domain style host matching:
// the pattern (with optional "*." stripped) matches the host itself and any
// subdomain at any depth, dot-boundary respected. Patterns with other wildcards
// fall back to glob matching.
func HostPatternMatches(pattern, host string) bool {
	h := strings.ToLower(host)
	p := strings.ToLower(pattern)
	base := strings.TrimPrefix(p, "*.")
	if strings.ContainsAny(base, "*?[") {
		return globMatches(p, h) || globMatches(base, h)
	}
	return h == base || strings.HasSuffix(h, "."+base)
}

func matchesRule(rule Rule, rawURL, host, scheme string) (bool, string) {
	if rule.Scheme != "" {
		if scheme == "" || !strings.EqualFold(scheme, rule.Scheme) {
			return false, fmt.Sprintf("scheme %q != %q", rule.Scheme, scheme)
		}
	}
	if rule.HostGlob != "" {
		if host == "" || !HostPatternMatches(rule.HostGlob, host) {
			return false, fmt.Sprintf("host_glob %q did not match host %q", rule.HostGlob, host)
		}
	}
	if rule.URLContains != "" {
		if !strings.Contains(strings.ToLower(rawURL), strings.ToLower(rule.URLContains)) {
			return false, fmt.Sprintf("url_contains %q not in url", rule.URLContains)
		}
	}
	if rule.URLRegex != "" {
		re, err := regexp.Compile(rule.URLRegex)
		if err != nil {
			return false, fmt.Sprintf("invalid url_regex: %v", err)
		}
		if !re.MatchString(rawURL) {
			return false, fmt.Sprintf("url_regex %q did not match url", rule.URLRegex)
		}
	}
	return true, ""
}

func globMatches(pattern, host string) bool {
	ok, err := doublestar.Match(pattern, host)
	return err == nil && ok
}
