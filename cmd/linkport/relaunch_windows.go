//go:build windows

package main

import (
	"os"
	"os/exec"
	"syscall"
)

const detachedProcess = 0x00000008

func spawnRestartSelf() {
	exe, err := os.Executable()
	if err != nil {
		return
	}
	cmd := exec.Command(exe, "restart")
	cmd.SysProcAttr = &syscall.SysProcAttr{CreationFlags: detachedProcess}
	_ = cmd.Start()
}
