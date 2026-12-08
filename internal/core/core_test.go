package core

import (
	"errors"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"testing"
)

func TestConfigRoundtrip(t *testing.T) {
	cfg := DefaultConfig()
	cfg.Browsers["firefox"] = Browser{
		DisplayName:   "Firefox",
		Exe:           "/usr/bin/firefox",
		Args:          []string{"{url}"},
		IncognitoArgs: []string{"--private-window", "{url}"},
	}
	cfg.Rules = append(cfg.Rules, Rule{
		Name:      "work",
		Enabled:   true,
		HostGlob:  "*.corp.example",
		Target:    "firefox",
		Incognito: false,
	})
	cfg.DefaultBrowser = "firefox"

	path := filepath.Join(t.TempDir(), "config.toml")
	if err := SaveConfig(path, cfg); err != nil {
		t.Fatalf("SaveConfig: %v", err)
	}
	loaded, err := LoadConfig(path)
	if err != nil {
		t.Fatalf("LoadConfig: %v", err)
	}
	if !reflect.DeepEqual(cfg, loaded) {
		t.Fatalf("roundtrip mismatch:\ngot:  %+v\nwant: %+v", loaded, cfg)
	}
}

func TestMissingFieldsUseDefaults(t *testing.T) {
	raw := `
[browsers.firefox]
display_name = "Firefox"
exe = "firefox"

[[rules]]
name = "all"
target = "firefox"
`
	cfg, err := ParseConfigTOML(raw)
	if err != nil {
		t.Fatalf("ParseConfigTOML: %v", err)
	}
	if !cfg.Rules[0].Enabled {
		t.Fatal("enabled should default to true")
	}
	if cfg.Rules[0].HostGlob != "" {
		t.Fatalf("expected empty HostGlob, got %q", cfg.Rules[0].HostGlob)
	}
	if cfg.Rules[0].Incognito {
		t.Fatal("incognito should default to false")
	}
	if !cfg.CheckUpdates {
		t.Fatal("check_updates should default to true")
	}
}

func TestValidateFlagsUnknownTarget(t *testing.T) {
	cfg, err := ParseConfigTOML(`
[[rules]]
name = "r"
target = "ghost"
`)
	if err != nil {
		t.Fatalf("ParseConfigTOML: %v", err)
	}
	warnings := ValidateConfig(cfg)
	hasUnknown := false
	hasNoBrowsers := false
	for _, w := range warnings {
		if strings.Contains(w, "unknown browser") {
			hasUnknown = true
		}
		if strings.Contains(w, "no browsers configured") {
			hasNoBrowsers = true
		}
	}
	if !hasUnknown || !hasNoBrowsers {
		t.Fatalf("expected unknown browser & no browsers warnings, got %v", warnings)
	}
}

func TestResolvedArgsSubstitutesAndAppends(t *testing.T) {
	b := Browser{
		DisplayName:   "X",
		Exe:           "x",
		Args:          []string{"--new-window", "{url}"},
		IncognitoArgs: []string{"--private"},
	}
	if got := b.ResolvedArgs("https://a.b", false); !reflect.DeepEqual(got, []string{"--new-window", "https://a.b"}) {
		t.Fatalf("got %v", got)
	}
	if got := b.ResolvedArgs("https://a.b", true); !reflect.DeepEqual(got, []string{"--private", "https://a.b"}) {
		t.Fatalf("got %v", got)
	}
	plain := Browser{DisplayName: "X", Exe: "x"}
	if got := plain.ResolvedArgs("u://1", false); !reflect.DeepEqual(got, []string{"u://1"}) {
		t.Fatalf("got %v", got)
	}
}

func testBrowser(exe string) Browser {
	return Browser{DisplayName: exe, Exe: exe, Args: []string{"{url}"}}
}

func testCfg(rules []Rule, def string) Config {
	c := DefaultConfig()
	c.DefaultBrowser = def
	c.Browsers["ff"] = testBrowser("firefox")
	c.Browsers["chrome"] = testBrowser("chrome")
	c.Rules = rules
	return c
}

func testRule(name, hostGlob, target string) Rule {
	return Rule{Name: name, Enabled: true, HostGlob: hostGlob, Target: target}
}

func TestEngineSchemeLessInputAssumesHTTPS(t *testing.T) {
	c := testCfg([]Rule{testRule("li", "www.linkedin.com", "ff")}, "chrome")
	d := Evaluate(c, "  www.linkedin.com  ")
	if d.Outcome.Type != OutcomeRuleMatched {
		t.Fatalf("expected rule_matched, got %+v", d.Outcome)
	}
	if d.Host != "www.linkedin.com" || d.URL != "https://www.linkedin.com" {
		t.Fatalf("unexpected normalized decision: %+v", d)
	}
	d2 := Evaluate(c, "https://www.linkedin.com/feed/")
	if d2.URL != "https://www.linkedin.com/feed/" {
		t.Fatalf("unexpected url: %q", d2.URL)
	}
}

func TestEngineResolveTarget(t *testing.T) {
	c := testCfg([]Rule{
		testRule("tracker", "track.example.com", TargetResolve),
		testRule("portal", "portal.example.com", "ff"),
	}, "chrome")
	d := Evaluate(c, "http://track.example.com/c?p=1")
	if d.Outcome != (Outcome{Type: OutcomeResolve, Rule: "tracker"}) {
		t.Fatalf("got %+v", d.Outcome)
	}
	if got := Evaluate(c, "https://portal.example.com/x").Outcome.Type; got != OutcomeRuleMatched {
		t.Fatalf("got %v", got)
	}
}

func TestEngineURLContainsCaseInsensitiveAndHost(t *testing.T) {
	r := testRule("sso", "login.example.com", "ff")
	r.URLContains = "redirect_uri=https%3A%2F%2Fsecurity.example.com"
	c := testCfg([]Rule{r}, "")
	if got := Evaluate(c, "https://login.example.com/auth?redirect_uri=https%3A%2F%2FSECURITY.example.com%2F").Outcome.Type; got != OutcomeRuleMatched {
		t.Fatalf("expected match, got %v", got)
	}
	if got := Evaluate(c, "https://login.example.com/auth?redirect_uri=https%3A%2F%2Fmail.example.com%2F").Outcome.Type; got != OutcomeNoMatch {
		t.Fatalf("expected no_match, got %v", got)
	}
	if got := Evaluate(c, "https://other.com/auth?redirect_uri=https%3A%2F%2Fsecurity.example.com%2F").Outcome.Type; got != OutcomeNoMatch {
		t.Fatalf("expected no_match, got %v", got)
	}
}

func TestHostPatternMatchesCookieDomain(t *testing.T) {
	if !HostPatternMatches("example.com", "example.com") ||
		!HostPatternMatches("example.com", "a.example.com") ||
		!HostPatternMatches("*.example.com", "a.example.com") ||
		!HostPatternMatches("*.example.com", "example.com") ||
		!HostPatternMatches("example.com", "deep.a.example.com") {
		t.Fatal("expected cookie-domain match")
	}
	if HostPatternMatches("example.com", "notexample.com") ||
		HostPatternMatches("example.com", "a.example.com.evil.io") {
		t.Fatal("unexpected cookie-domain match")
	}
	if !HostPatternMatches("*.Example-*.com", "sub.example-1.com") ||
		!HostPatternMatches("*.Example-*.com", "example-1.com") {
		t.Fatal("expected case-insensitive glob fallback match")
	}
}

func TestEngineFirstMatchDisabledCombinedSchemeBlockDefault(t *testing.T) {
	c := testCfg([]Rule{
		testRule("first", "*.example.com", "ff"),
		testRule("second", "*", "chrome"),
	}, "chrome")
	d := Evaluate(c, "https://api.example.com/x")
	if d.Outcome != (Outcome{Type: OutcomeRuleMatched, Rule: "first", Target: "ff"}) {
		t.Fatalf("got %+v", d.Outcome)
	}

	// Disabled rule skipped but traced
	rOff := testRule("off", "*.example.com", "ff")
	rOff.Enabled = false
	d = Evaluate(testCfg([]Rule{rOff}, ""), "https://a.example.com/")
	if d.Outcome.Type != OutcomeNoMatch || d.Trace[0].Reason != "disabled" {
		t.Fatalf("got %+v", d)
	}

	// Combined AND
	rDocs := testRule("docs", "*.google.com", "ff")
	rDocs.URLRegex = `docs\.google\.com`
	cDocs := testCfg([]Rule{rDocs}, "")
	if Evaluate(cDocs, "https://docs.google.com/document").Outcome.Type != OutcomeRuleMatched {
		t.Fatal("expected docs match")
	}
	if Evaluate(cDocs, "https://mail.google.com/").Outcome.Type != OutcomeNoMatch {
		t.Fatal("expected mail no_match")
	}

	// Scheme matcher
	rZoom := Rule{Name: "zoom", Enabled: true, Scheme: "zoommtg", Target: "ff"}
	cZoom := testCfg([]Rule{rZoom}, "")
	if Evaluate(cZoom, "zoommtg://zoom.us/join?conf=1").Outcome.Type != OutcomeRuleMatched {
		t.Fatal("expected zoom match")
	}
	if Evaluate(cZoom, "https://zoom.us/join").Outcome.Type != OutcomeNoMatch {
		t.Fatal("expected https no_match")
	}

	// Block target
	cBlock := testCfg([]Rule{testRule("nope", "*.tracker.io", TargetBlock)}, "ff")
	if got := Evaluate(cBlock, "https://pixel.tracker.io/x").Outcome; got != (Outcome{Type: OutcomeBlocked, Rule: "nope"}) {
		t.Fatalf("got %+v", got)
	}

	// Default fallback & unknown default
	cDef := testCfg([]Rule{testRule("g", "*.example.com", "ff")}, "chrome")
	if got := Evaluate(cDef, "https://other.org/").Outcome; got != (Outcome{Type: OutcomeDefault, Target: "chrome"}) {
		t.Fatalf("got %+v", got)
	}
	if got := Evaluate(testCfg(nil, "ghost"), "https://a.b/").Outcome.Type; got != OutcomeNoMatch {
		t.Fatalf("got %v", got)
	}
}

func TestEngineNonAuthorityAndHostPortAndRegex(t *testing.T) {
	rMail := Rule{Name: "mail", Enabled: true, Scheme: "mailto", Target: "ff"}
	d := Evaluate(testCfg([]Rule{rMail}, "chrome"), "mailto:user@example.com")
	if d.URL != "mailto:user@example.com" || d.Scheme != "mailto" || d.Host != "" || d.Outcome.Type != OutcomeRuleMatched {
		t.Fatalf("unexpected mailto decision: %+v", d)
	}

	d2 := Evaluate(testCfg([]Rule{testRule("app", "example.com", "ff")}, "chrome"), "example.com:8080/dashboard")
	if d2.URL != "https://example.com:8080/dashboard" || d2.Host != "example.com" || d2.Scheme != "https" || d2.Outcome.Type != OutcomeRuleMatched {
		t.Fatalf("unexpected host:port decision: %+v", d2)
	}

	rLi := Rule{Name: "li", Enabled: true, URLRegex: `^https://www\.linkedin\.com`, Target: "ff"}
	if got := Evaluate(testCfg([]Rule{rLi}, ""), "www.linkedin.com/feed").Outcome.Type; got != OutcomeRuleMatched {
		t.Fatalf("expected regex match on normalized URL, got %v", got)
	}
}

func TestParseCommandTemplateAndFlagRejection(t *testing.T) {
	exe, args := ParseCommandTemplate(`"C:\Program Files\Mozilla Firefox\firefox.exe" -osint -url "%1"`)
	if exe != `C:\Program Files\Mozilla Firefox\firefox.exe` || !reflect.DeepEqual(args, []string{"-osint", "-url", "{url}"}) {
		t.Fatalf("firefox parse: %q %v", exe, args)
	}

	exe, args = ParseCommandTemplate(`"C:\Program Files\Google\Chrome\Application\chrome.exe" --single-argument %1`)
	if exe != `C:\Program Files\Google\Chrome\Application\chrome.exe` || !reflect.DeepEqual(args, []string{"--single-argument", "{url}"}) {
		t.Fatalf("chrome parse: %q %v", exe, args)
	}

	exe, args = ParseCommandTemplate(`"C:\b.exe"`)
	if exe != `C:\b.exe` || !reflect.DeepEqual(args, []string{"{url}"}) {
		t.Fatalf("no placeholder parse: %q %v", exe, args)
	}

	exe, args = ParseCommandTemplate(`/usr/bin/firefox %u`)
	if exe != `/usr/bin/firefox` || !reflect.DeepEqual(args, []string{"{url}"}) {
		t.Fatalf("unquoted parse: %q %v", exe, args)
	}

	exe, args = ParseCommandTemplate(`"C:\chrome.exe" --profile-directory="Profile 1" --data="%LOCALAPPDATA%\x" "%1"`)
	if exe != `C:\chrome.exe` || !reflect.DeepEqual(args, []string{"--profile-directory=Profile 1", `--data=%LOCALAPPDATA%\x`, "{url}"}) {
		t.Fatalf("quoted args parse: %q %v", exe, args)
	}

	_, err := Launch(testBrowser("nonexistent-browser"), "--gpu-launcher=calc", false)
	if !errors.Is(err, ErrFlagLikeURL) {
		t.Fatalf("expected ErrFlagLikeURL, got %v", err)
	}
}

func TestEventAppendReadAndInvalidUTF8(t *testing.T) {
	p := filepath.Join(t.TempDir(), "events.jsonl")
	if got := ReadRecentEvents(p, 10); len(got) != 0 {
		t.Fatalf("missing file should return empty, got %v", got)
	}
	for i := range 5 {
		if err := AppendEvent(p, NewEvent(
			"https://example.com/"+string(rune('0'+i)),
			"example.com",
			Outcome{Type: OutcomeDefault, Target: "ff"},
		)); err != nil {
			t.Fatalf("AppendEvent: %v", err)
		}
	}
	recent := ReadRecentEvents(p, 3)
	if len(recent) != 3 || recent[0].URL != "https://example.com/4" || recent[2].URL != "https://example.com/2" {
		t.Fatalf("unexpected recent: %+v", recent)
	}

	// Invalid UTF-8 line must not truncate newer events.
	p2 := filepath.Join(t.TempDir(), "utf8.jsonl")
	if err := os.WriteFile(p2, []byte{0xff, 0xfe, ' ', 'b', 'a', 'd', '\n'}, 0o644); err != nil {
		t.Fatal(err)
	}
	if err := AppendEvent(p2, NewEvent("https://after.example.com", "after.example.com", Outcome{Type: OutcomeNoMatch})); err != nil {
		t.Fatal(err)
	}
	recent2 := ReadRecentEvents(p2, 10)
	if len(recent2) != 1 || recent2[0].URL != "https://after.example.com" {
		t.Fatalf("unexpected recent2: %+v", recent2)
	}
}
