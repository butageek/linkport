package update

import (
	"strings"
	"testing"
)

func TestNewerVersionsDetected(t *testing.T) {
	cases := [][2]string{
		{"v0.5.0", "0.4.9"},
		{"0.4.2", "v0.4.1"},
		{"1.0.0", "0.9.9"},
		{"0.10.0", "v0.9.0"},
		{"0.2.10", "0.2.9"},
	}
	for _, tc := range cases {
		if !IsNewer(tc[0], tc[1]) {
			t.Errorf("expected IsNewer(%q, %q) == true", tc[0], tc[1])
		}
	}
}

func TestSameOlderAndUnparseableNotNewer(t *testing.T) {
	cases := [][2]string{
		{"v0.4.0", "0.4.0"},
		{"v0.3.9", "0.4.0"},
		{"garbage", "0.4.0"},
		{"v0.5.0-beta", "0.4.0"},
		{"", "0.4.0"},
		{"0.5", "0.4.9"},
		{"0.5.0", "0.4"},
	}
	for _, tc := range cases {
		if IsNewer(tc[0], tc[1]) {
			t.Errorf("expected IsNewer(%q, %q) == false", tc[0], tc[1])
		}
	}
}

func TestTrayLabels(t *testing.T) {
	if got := TrayActionText(nil); got != "Check for updates…" {
		t.Fatalf("got %q", got)
	}
	if got := TrayStatusText(nil); got != "No update check yet" {
		t.Fatalf("got %q", got)
	}
	avail := Succeeded("0.2.1", "0.3.0")
	if got := TrayActionText(&avail); got != "Install update v0.3.0…" {
		t.Fatalf("got %q", got)
	}
	if got := TrayStatusText(&avail); got != "v0.3.0 available (running v0.2.1)" {
		t.Fatalf("got %q", got)
	}
	fresh := Succeeded("0.2.1", "0.2.1")
	if got := TrayActionText(&fresh); got != "Check for updates…" {
		t.Fatalf("got %q", got)
	}
	if got := TrayStatusText(&fresh); got != "Up to date (v0.2.1)" {
		t.Fatalf("got %q", got)
	}
	failed := Failed("0.2.1", "no dns")
	if got := TrayStatusText(&failed); got != "Update check failed" {
		t.Fatalf("got %q", got)
	}
	act, st := TrayInstallingText(&avail)
	if act != "Installing v0.3.0…" || !strings.Contains(st, "restarts when done") {
		t.Fatalf("got %q / %q", act, st)
	}
	act, st = TrayFailedText(&avail)
	if act != "Install update v0.3.0…" || !strings.Contains(st, "update.log") {
		t.Fatalf("got %q / %q", act, st)
	}
}

func TestInstallerScript(t *testing.T) {
	s := InstallerScript()
	if !strings.HasPrefix(s, "$ErrorActionPreference = 'Stop';") {
		t.Fatalf("missing ErrorActionPreference: %s", s)
	}
	if !strings.Contains(s, "irm https://raw.githubusercontent.com/"+Repo+"/main/tools/install.ps1 -OutFile $p") {
		t.Fatalf("missing download command: %s", s)
	}
	if !strings.Contains(s, "& $p") || !strings.Contains(s, "finally") {
		t.Fatalf("missing invocation/cleanup: %s", s)
	}
}
