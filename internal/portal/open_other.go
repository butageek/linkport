//go:build !windows

package portal

import "os/exec"

func openInSystemBrowser(rawURL string) {
	_ = exec.Command("xdg-open", rawURL).Start()
}
