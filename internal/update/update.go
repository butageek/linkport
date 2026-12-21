package update

import (
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"strconv"
	"strings"
	"sync/atomic"
	"time"

	"github.com/butageek/linkport/internal/version"
)

const (
	Repo    = "butageek/linkport"
	timeout = 10 * time.Second
)

// CheckResult is the outcome of one GitHub releases/latest check.
type CheckResult struct {
	Current   string `json:"current"`
	Latest    string `json:"latest,omitempty"`
	Available bool   `json:"available"`
	URL       string `json:"url"`
	Error     string `json:"error,omitempty"`
}

func ReleasesURL() string {
	return "https://github.com/" + Repo + "/releases/latest"
}

func Succeeded(current, latest string) CheckResult {
	return CheckResult{
		Current:   current,
		Latest:    latest,
		Available: IsNewer(latest, current),
		URL:       ReleasesURL(),
	}
}

func Failed(current, errMsg string) CheckResult {
	return CheckResult{
		Current: current,
		URL:     ReleasesURL(),
		Error:   errMsg,
	}
}

// Check queries GitHub releases/latest and compares against version.Version.
func Check() CheckResult {
	cur := version.Version
	tag, err := fetchLatestTag()
	if err != nil {
		return Failed(cur, err.Error())
	}
	return Succeeded(cur, StripV(tag))
}

func fetchLatestTag() (string, error) {
	tr := &http.Transport{DisableKeepAlives: true}
	defer tr.CloseIdleConnections()
	client := &http.Client{Timeout: timeout, Transport: tr}
	req, err := http.NewRequest(http.MethodGet, "https://api.github.com/repos/"+Repo+"/releases/latest", nil)
	if err != nil {
		return "", err
	}
	req.Header.Set("User-Agent", fmt.Sprintf("linkport/%s (+https://github.com/%s)", version.Version, Repo))
	req.Header.Set("Accept", "application/vnd.github+json")
	resp, err := client.Do(req)
	if err != nil {
		return "", fmt.Errorf("request failed: %w", err)
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		return "", fmt.Errorf("request failed: HTTP %d", resp.StatusCode)
	}
	body, err := io.ReadAll(io.LimitReader(resp.Body, 1<<20))
	if err != nil {
		return "", fmt.Errorf("response read failed: %w", err)
	}
	var payload struct {
		TagName string `json:"tag_name"`
	}
	if err := json.Unmarshal(body, &payload); err != nil {
		return "", fmt.Errorf("unexpected response: %w", err)
	}
	tag := strings.TrimSpace(payload.TagName)
	if tag == "" {
		return "", errors.New("empty tag_name")
	}
	return tag, nil
}

func StripV(tag string) string {
	s := strings.TrimSpace(tag)
	s = strings.TrimLeft(s, "vV")
	return strings.TrimSpace(s)
}

// IsNewer compares strict 3-part numeric major.minor.patch versions.
// Unparseable tags or prerelease suffixes return false.
func IsNewer(latest, current string) bool {
	lp, ok1 := parseSemver(StripV(latest))
	cp, ok2 := parseSemver(StripV(current))
	if !ok1 || !ok2 {
		return false
	}
	for i := range 3 {
		if lp[i] != cp[i] {
			return lp[i] > cp[i]
		}
	}
	return false
}

func parseSemver(v string) ([3]uint64, bool) {
	var out [3]uint64
	parts := strings.Split(strings.TrimSpace(v), ".")
	if len(parts) != 3 {
		return out, false
	}
	for i, p := range parts {
		if p == "" {
			return out, false
		}
		n, err := strconv.ParseUint(p, 10, 64)
		if err != nil {
			return out, false
		}
		out[i] = n
	}
	return out, true
}

func TrayActionText(checked *CheckResult) string {
	if checked != nil && checked.Available {
		latest := checked.Latest
		if latest == "" {
			latest = "?"
		}
		return fmt.Sprintf("Install update v%s…", latest)
	}
	return "Check for updates…"
}

func TrayStatusText(checked *CheckResult) string {
	if checked == nil {
		return "No update check yet"
	}
	if checked.Available {
		latest := checked.Latest
		if latest == "" {
			latest = "?"
		}
		return fmt.Sprintf("v%s available (running v%s)", latest, checked.Current)
	}
	if checked.Error != "" {
		return "Update check failed"
	}
	return fmt.Sprintf("Up to date (v%s)", checked.Current)
}

func TrayInstallingText(checked *CheckResult) (action, status string) {
	latest := "?"
	if checked != nil && checked.Latest != "" {
		latest = checked.Latest
	}
	return fmt.Sprintf("Installing v%s…", latest),
		fmt.Sprintf("Downloading and installing v%s — Linkport restarts when done", latest)
}

func TrayFailedText(checked *CheckResult) (action, status string) {
	return TrayActionText(checked), "Update did not complete — see update.log in the config folder"
}

// InstallerScript returns the PS 5.1-safe command that downloads tools/install.ps1
// to a unique temp file and executes it.
func InstallerScript() string {
	return InstallerScriptFor("")
}

// InstallerScriptFor is InstallerScript optionally passing -InstallDir so
// custom install locations upgrade in place. installDir is embedded as a
// PowerShell single-quoted string (embedded quotes doubled).
func InstallerScriptFor(installDir string) string {
	invoke := "& $p"
	if installDir != "" {
		escaped := strings.ReplaceAll(installDir, "'", "''")
		invoke += " -InstallDir '" + escaped + "'"
	}
	return fmt.Sprintf(
		"$ErrorActionPreference = 'Stop'; "+
			"[Net.ServicePointManager]::SecurityProtocol = [Net.ServicePointManager]::SecurityProtocol -bor [Net.SecurityProtocolType]::Tls12; "+
			"$p = Join-Path (Resolve-Path -LiteralPath $env:TEMP).Path ('linkport-install-' + [guid]::NewGuid().ToString('N') + '.ps1'); "+
			"try { "+
			"irm https://raw.githubusercontent.com/%s/main/tools/install.ps1 -OutFile $p; "+
			"%s "+
			"} finally { "+
			"try { Remove-Item -LiteralPath $p -ErrorAction SilentlyContinue } catch { } "+
			"}",
		Repo,
		invoke,
	)
}

var installing atomic.Bool

func IsInstalling() bool {
	return installing.Load()
}
