package core

import (
	"fmt"
	"regexp"
	"strings"

	"github.com/bmatcuk/doublestar/v4"
)

// RuleAuditRef describes one enabled rule referenced by a cleanup finding.
type RuleAuditRef struct {
	Index     int      `json:"index"`
	Name      string   `json:"name"`
	Matchers  []string `json:"matchers"`
	Target    string   `json:"target"`
	Incognito bool     `json:"incognito"`
	Reasons   []string `json:"reasons,omitempty"`
}

// DuplicateRuleGroup is a set of enabled rules with identical matchers and
// the same effective target; only Keep needs to remain.
type DuplicateRuleGroup struct {
	Keep   RuleAuditRef   `json:"keep"`
	Remove []RuleAuditRef `json:"remove"`
}

// ConflictRuleGroup is a set of enabled rules with identical matchers but
// differing targets, listed in priority order (first matches, rest are shadowed).
type ConflictRuleGroup struct {
	Rules []RuleAuditRef `json:"rules"`
}

// RuleAuditReport summarizes static cleanup opportunities among enabled rules.
type RuleAuditReport struct {
	Dead       []RuleAuditRef       `json:"dead"`
	Duplicates []DuplicateRuleGroup `json:"duplicates"`
	Conflicts  []ConflictRuleGroup  `json:"conflicts"`
}

type matcherKey struct {
	hostGlob    string
	urlContains string
	urlRegex    string
	scheme      string
}

type actionKey struct {
	target    string
	incognito bool
}

var schemePattern = regexp.MustCompile(`^[A-Za-z][A-Za-z0-9+.-]*$`)

func normalizedMatcherKey(rule Rule) matcherKey {
	hostGlob := strings.ToLower(rule.HostGlob)
	// "*." is an alias only when the remainder has no glob wildcards
	// (see HostPatternMatches); "*.foo-*.com" matches different hosts
	// than "foo-*.com" and must not be grouped with it.
	if base := strings.TrimPrefix(hostGlob, "*."); !strings.ContainsAny(base, "*?[") {
		hostGlob = base
	}
	return matcherKey{
		hostGlob:    hostGlob,
		urlContains: strings.ToLower(rule.URLContains),
		urlRegex:    rule.URLRegex,
		scheme:      strings.ToLower(rule.Scheme),
	}
}

func effectiveActionKey(rule Rule) actionKey {
	// Block/Resolve ignore incognito in Evaluate, so it must not split duplicates.
	incognito := rule.Incognito && rule.Target != TargetBlock && rule.Target != TargetResolve
	return actionKey{target: rule.Target, incognito: incognito}
}

func ruleMatcherSummary(rule Rule) []string {
	parts := make([]string, 0, 4)
	if rule.HostGlob != "" {
		parts = append(parts, "host: "+rule.HostGlob)
	}
	if rule.URLContains != "" {
		parts = append(parts, "contains: "+rule.URLContains)
	}
	if rule.URLRegex != "" {
		parts = append(parts, "regex: "+rule.URLRegex)
	}
	if rule.Scheme != "" {
		parts = append(parts, "scheme: "+rule.Scheme)
	}
	return parts
}

// ruleProblems reports static reasons a rule can never work.
func ruleProblems(cfg Config, rule Rule) []string {
	var problems []string
	if rule.Target != TargetBlock && rule.Target != TargetResolve {
		if rule.Target == "" {
			problems = append(problems, "missing target browser")
		} else if b, ok := cfg.Browsers[rule.Target]; !ok {
			problems = append(problems, fmt.Sprintf("target browser %q is not configured", rule.Target))
		} else if strings.TrimSpace(b.Exe) == "" {
			problems = append(problems, fmt.Sprintf("target browser %q has no executable path", rule.Target))
		}
	}
	if rule.HostGlob != "" {
		if !doublestar.ValidatePattern(rule.HostGlob) {
			problems = append(problems, fmt.Sprintf("invalid host_glob %q", rule.HostGlob))
		} else if rule.HostGlob == "*." || strings.ContainsAny(rule.HostGlob, "/ \t\r\n") || strings.HasPrefix(rule.HostGlob, ".") {
			problems = append(problems, fmt.Sprintf("host_glob %q cannot match a hostname", rule.HostGlob))
		}
	}
	if rule.URLRegex != "" {
		if _, err := regexp.Compile(rule.URLRegex); err != nil {
			problems = append(problems, fmt.Sprintf("invalid url_regex: %v", err))
		}
	}
	if rule.Scheme != "" && !schemePattern.MatchString(rule.Scheme) {
		problems = append(problems, fmt.Sprintf("invalid scheme %q", rule.Scheme))
	}
	return problems
}

// AuditRules inspects enabled rules statically for broken rules, duplicates,
// and conflicting duplicates. It does not depend on routing history.
func AuditRules(cfg Config) RuleAuditReport {
	report := RuleAuditReport{
		Dead:       []RuleAuditRef{},
		Duplicates: []DuplicateRuleGroup{},
		Conflicts:  []ConflictRuleGroup{},
	}

	refFor := func(i int, reasons []string) RuleAuditRef {
		rule := cfg.Rules[i]
		return RuleAuditRef{
			Index:     i,
			Name:      rule.Name,
			Matchers:  ruleMatcherSummary(rule),
			Target:    rule.Target,
			Incognito: rule.Incognito,
			Reasons:   reasons,
		}
	}

	groups := make(map[matcherKey][]int)
	var order []matcherKey
	for i, rule := range cfg.Rules {
		if !rule.Enabled {
			continue
		}
		if problems := ruleProblems(cfg, rule); len(problems) > 0 {
			report.Dead = append(report.Dead, refFor(i, problems))
			continue
		}
		key := normalizedMatcherKey(rule)
		if _, ok := groups[key]; !ok {
			order = append(order, key)
		}
		groups[key] = append(groups[key], i)
	}

	for _, key := range order {
		indices := groups[key]
		if len(indices) < 2 {
			continue
		}
		firstAction := effectiveActionKey(cfg.Rules[indices[0]])
		allSame := true
		for _, i := range indices[1:] {
			if effectiveActionKey(cfg.Rules[i]) != firstAction {
				allSame = false
				break
			}
		}
		if allSame {
			group := DuplicateRuleGroup{
				Keep:   refFor(indices[0], nil),
				Remove: make([]RuleAuditRef, 0, len(indices)-1),
			}
			for _, i := range indices[1:] {
				group.Remove = append(group.Remove, refFor(i, nil))
			}
			report.Duplicates = append(report.Duplicates, group)
		} else {
			group := ConflictRuleGroup{Rules: make([]RuleAuditRef, 0, len(indices))}
			for _, i := range indices {
				group.Rules = append(group.Rules, refFor(i, nil))
			}
			report.Conflicts = append(report.Conflicts, group)
		}
	}

	return report
}
