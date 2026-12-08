package open

import (
	"testing"

	"github.com/butageek/linkport/internal/core"
)

func testOpenCfg(rules []core.Rule, redirectHosts []string, def string) core.Config {
	c := core.DefaultConfig()
	c.Browsers["ff"] = core.Browser{
		DisplayName: "Firefox",
		Exe:         "firefox",
		Args:        []string{"{url}"},
	}
	c.DefaultBrowser = def
	c.Rules = rules
	c.RedirectHosts = redirectHosts
	return c
}

func resolveRule() core.Rule {
	return core.Rule{
		Name:     "tracker",
		Enabled:  true,
		HostGlob: "127.0.0.1",
		Target:   core.TargetResolve,
	}
}

const deadLink = "http://127.0.0.1:1/x"

func TestResolveRuleDegradesToDefaultWhenUnresolved(t *testing.T) {
	c := testOpenCfg([]core.Rule{resolveRule()}, nil, "ff")
	d := Decide(c, deadLink)
	if d.Outcome != (core.Outcome{Type: core.OutcomeDefault, Target: "ff"}) {
		t.Fatalf("got %+v", d.Outcome)
	}
	if d.URL != deadLink || d.ResolvedURL != "" {
		t.Fatalf("unexpected urls: url=%q resolved=%q", d.URL, d.ResolvedURL)
	}
	if len(d.Trace) == 0 || !d.Trace[0].Matched {
		t.Fatalf("resolve rule should still trace as matched: %+v", d.Trace)
	}
}

func TestResolveRuleWithoutDefaultDegradesToNoMatch(t *testing.T) {
	c := testOpenCfg([]core.Rule{resolveRule()}, nil, "")
	if got := Decide(c, deadLink).Outcome.Type; got != core.OutcomeNoMatch {
		t.Fatalf("got %v", got)
	}
}

func TestLegacyRedirectHostsKeepTerminalOutcome(t *testing.T) {
	c := testOpenCfg(nil, []string{"127.0.0.1"}, "ff")
	d := Decide(c, deadLink)
	if d.Outcome != (core.Outcome{Type: core.OutcomeDefault, Target: "ff"}) || d.ResolvedURL != "" {
		t.Fatalf("got %+v", d)
	}
}
