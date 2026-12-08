//go:build windows

package portal

import (
	"os/exec"
	"syscall"
)

const createNoWindow = 0x08000000

func openInSystemBrowser(rawURL string) {
	cmd := exec.Command("cmd", "/C", "start", "", rawURL)
	cmd.SysProcAttr = &syscall.SysProcAttr{CreationFlags: createNoWindow}
	_ = cmd.Start()
}
