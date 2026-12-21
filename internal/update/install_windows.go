//go:build windows

package update

import (
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"syscall"

	"github.com/butageek/linkport/internal/paths"
	"github.com/butageek/linkport/internal/win"
)

const createNoWindow = 0x08000000

// InstallInBackground spawns the official PowerShell installer hidden with
// stdout+stderr logged to update.log. If the installer exits while this daemon
// is still alive, onFailed is called.
func InstallInBackground(checked *CheckResult, onStart, onFailed func()) error {
	if checked == nil || !checked.Available {
		return errors.New("no update is available")
	}
	if !installing.CompareAndSwap(false, true) {
		return errors.New("an update is already being installed")
	}
	if onStart != nil {
		onStart()
	}
	logPath := paths.UpdateLogPath()
	go func() {
		cmd, logFile, err := startInstaller(logPath)
		if err != nil {
			fmt.Fprintf(os.Stderr, "linkport: cannot start the update installer: %v\n", err)
		} else {
			waitErr := cmd.Wait()
			_ = logFile.Close()
			fmt.Fprintf(os.Stderr, "linkport: update installer exited early (%v) — see %s\n", waitErr, logPath)
		}
		installing.Store(false)
		if onFailed != nil {
			onFailed()
		}
	}()
	return nil
}

func startInstaller(logPath string) (*exec.Cmd, *os.File, error) {
	if err := os.MkdirAll(filepath.Dir(logPath), 0o755); err != nil {
		return nil, nil, err
	}
	f, err := os.Create(logPath)
	if err != nil {
		return nil, nil, err
	}
	// Upgrade in place: pass the running executable's directory so a
	// custom install location is not duplicated into the default one.
	installDir := ""
	if exe, err := os.Executable(); err == nil {
		installDir = filepath.Dir(exe)
	}
	cmd := exec.Command(
		win.PowershellExe(),
		"-NoProfile",
		"-NonInteractive",
		"-ExecutionPolicy", "Bypass",
		"-Command", InstallerScriptFor(installDir),
	)
	cmd.SysProcAttr = &syscall.SysProcAttr{CreationFlags: createNoWindow}
	cmd.Stdout = f
	cmd.Stderr = f
	if err := cmd.Start(); err != nil {
		_ = f.Close()
		return nil, nil, err
	}
	return cmd, f, nil
}
