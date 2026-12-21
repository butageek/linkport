package core

import (
	"reflect"
	"strings"
	"testing"
)

func hasReason(ref RuleAuditRef, substr string) bool {
	for _, reason := range ref.Reasons {
		if strings.Contains(reason, substr) {
			return true
		}
	}
	return false
}

func TestAuditRulesNormalizesDuplicates(t *testing.T) {
	cfg := testCfg([]Rule{
		{
			Name:        "keep",
			Enabled:     true,
			HostGlob:    "*.Example.com",
			URLContains: "Foo",
			Scheme:      "HTTPS",
			Target:      "ff",
		},
		{
			Name:        "dup",
			Enabled:     true,
			HostGlob:    "example.com",
			URLContains: "foo",
			Scheme:      "https",
			Target:      "ff",
		},
		{
			Name:        "off",
			Enabled:     false,
			HostGlob:    "example.com",
			URLContains: "foo",
			Scheme:      "https",
			Target:      "ff",
		},
	}, "")

	report := AuditRules(cfg)
	if len(report.Duplicates) != 1 {
		t.Fatalf("expected 1 duplicate group, got %d: %+v", len(report.Duplicates), report.Duplicates)
	}
	group := report.Duplicates[0]
	if group.Keep.Index != 0 || group.Keep.Name != "keep" {
		t.Fatalf("unexpected keep: %+v", group.Keep)
	}
	if len(group.Remove) != 1 || group.Remove[0].Index != 1 || group.Remove[0].Name != "dup" {
		t.Fatalf("unexpected remove: %+v", group.Remove)
	}
	wantMatchers := []string{"host: *.Example.com", "contains: Foo", "scheme: HTTPS"}
	if !reflect.DeepEqual(group.Keep.Matchers, wantMatchers) {
		t.Fatalf("matchers = %v, want %v", group.Keep.Matchers, wantMatchers)
	}
	if len(report.Conflicts) != 0 || len(report.Dead) != 0 {
		t.Fatalf("unexpected conflicts/dead: %+v", report)
	}
}

func TestAuditRulesStarDotIsDeadNotCatchAllDuplicate(t *testing.T) {
	cfg := testCfg([]Rule{
		{Name: "catchall", Enabled: true, HostGlob: "", Target: "ff"},
		{Name: "star-dot", Enabled: true, HostGlob: "*.", Target: "ff"},
	}, "")
	report := AuditRules(cfg)
	if len(report.Dead) != 1 || report.Dead[0].Name != "star-dot" {
		t.Fatalf("expected star-dot dead, got %+v", report)
	}
	if !hasReason(report.Dead[0], `host_glob "*." cannot match a hostname`) {
		t.Fatalf("star-dot reasons = %v", report.Dead[0].Reasons)
	}
	if len(report.Duplicates) != 0 || len(report.Conflicts) != 0 {
		t.Fatalf("star-dot must not collide with catch-all: %+v", report)
	}
}

func TestAuditRulesWildcardBaseNotDuplicateOrConflict(t *testing.T) {
	// "*." is only an alias when the remainder has no wildcards (see
	// HostPatternMatches): foo-*.com and *.foo-*.com match different hosts.
	same := testCfg([]Rule{
		{Name: "a", Enabled: true, HostGlob: "foo-*.com", Target: "ff"},
		{Name: "b", Enabled: true, HostGlob: "*.foo-*.com", Target: "ff"},
	}, "")
	report := AuditRules(same)
	if len(report.Duplicates) != 0 || len(report.Conflicts) != 0 || len(report.Dead) != 0 {
		t.Fatalf("wildcard-base rules must not group (same target): %+v", report)
	}
	diff := testCfg([]Rule{
		{Name: "a", Enabled: true, HostGlob: "foo-*.com", Target: "ff"},
		{Name: "b", Enabled: true, HostGlob: "*.foo-*.com", Target: "chrome"},
	}, "")
	report = AuditRules(diff)
	if len(report.Duplicates) != 0 || len(report.Conflicts) != 0 || len(report.Dead) != 0 {
		t.Fatalf("wildcard-base rules must not group (diff target): %+v", report)
	}
	// Sanity: matching semantics really differ — *.foo-*.com also matches
	// subdomains of foo-*.com hosts, foo-*.com does not.
	if !HostPatternMatches("*.foo-*.com", "a.foo-1.com") || HostPatternMatches("foo-*.com", "a.foo-1.com") {
		t.Fatal("expected foo-*.com and *.foo-*.com to match different hosts")
	}
}

func TestAuditRulesIgnoresIncognitoForBlockAndResolve(t *testing.T) {
	cfg := testCfg([]Rule{
		{Name: "block-a", Enabled: true, HostGlob: "tracker.example", Target: TargetBlock, Incognito: true},
		{Name: "block-b", Enabled: true, HostGlob: "tracker.example", Target: TargetBlock, Incognito: false},
	}, "")

	report := AuditRules(cfg)
	if len(report.Duplicates) != 1 || len(report.Duplicates[0].Remove) != 1 {
		t.Fatalf("expected duplicate block rules, got %+v", report.Duplicates)
	}
}

func TestAuditRulesConflicts(t *testing.T) {
	cfg := testCfg([]Rule{
		{Name: "a", Enabled: true, HostGlob: "example.com", Target: "ff"},
		{Name: "b", Enabled: true, HostGlob: "*.example.com", Target: "chrome"},
		{Name: "c", Enabled: true, HostGlob: "example.com", Target: "ff", Incognito: true},
	}, "")

	report := AuditRules(cfg)
	if len(report.Conflicts) != 1 {
		t.Fatalf("expected 1 conflict group, got %+v", report.Conflicts)
	}
	rules := report.Conflicts[0].Rules
	if len(rules) != 3 {
		t.Fatalf("expected 3 rules in conflict, got %+v", rules)
	}
	for i, r := range rules {
		if r.Index != i {
			t.Fatalf("rule %d has index %d", i, r.Index)
		}
	}
	if len(report.Duplicates) != 0 || len(report.Dead) != 0 {
		t.Fatalf("unexpected duplicates/dead: %+v", report)
	}
}

func TestAuditRulesDeadProblems(t *testing.T) {
	cfg := testCfg([]Rule{
		{Name: "valid", Enabled: true, HostGlob: "ok.example", Target: "ff"},
		{Name: "missing-browser", Enabled: true, HostGlob: "a.example", Target: "ghost"},
		{Name: "empty-target", Enabled: true, HostGlob: "b.example", Target: ""},
		{Name: "empty-exe", Enabled: true, HostGlob: "c.example", Target: "empty"},
		{Name: "bad-host-url", Enabled: true, HostGlob: "https://example.com", Target: "ff"},
		{Name: "bad-host-dot", Enabled: true, HostGlob: ".example.com", Target: "ff"},
		{Name: "bad-host-glob", Enabled: true, HostGlob: "[bad", Target: "ff"},
		{Name: "bad-regex", Enabled: true, HostGlob: "r.example", URLRegex: "(", Target: "ff"},
		{Name: "bad-scheme", Enabled: true, Scheme: "https://", Target: "ff"},
		{Name: "off-broken", Enabled: false, HostGlob: "off.example", Target: "ghost"},
		{Name: "broken-dup", Enabled: true, HostGlob: "ok.example", Target: "ghost"},
	}, "")
	cfg.Browsers["empty"] = Browser{DisplayName: "Empty", Exe: "   "}

	report := AuditRules(cfg)
	if len(report.Dead) != 9 {
		t.Fatalf("expected 9 dead rules, got %d: %+v", len(report.Dead), report.Dead)
	}
	if len(report.Conflicts) != 0 || len(report.Duplicates) != 0 {
		t.Fatalf("broken rules should not form duplicate/conflict groups: %+v", report)
	}

	byName := make(map[string]RuleAuditRef, len(report.Dead))
	for _, r := range report.Dead {
		byName[r.Name] = r
	}
	cases := map[string]string{
		"missing-browser": "not configured",
		"empty-target":    "missing target browser",
		"empty-exe":       "no executable path",
		"bad-host-url":    "cannot match a hostname",
		"bad-host-dot":    "cannot match a hostname",
		"bad-host-glob":   "invalid host_glob",
		"bad-regex":       "invalid url_regex",
		"bad-scheme":      "invalid scheme",
		"broken-dup":      "not configured",
	}
	for name, reason := range cases {
		ref, ok := byName[name]
		if !ok {
			t.Fatalf("missing dead rule %q", name)
		}
		if !hasReason(ref, reason) {
			t.Fatalf("rule %q reasons = %v, want %q", name, ref.Reasons, reason)
		}
	}
	if _, ok := byName["valid"]; ok {
		t.Fatal("valid rule should not be dead")
	}
	if _, ok := byName["off-broken"]; ok {
		t.Fatal("disabled rule should be ignored")
	}
}
