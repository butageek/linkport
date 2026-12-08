//go:build !windows

package core

import "os/exec"

func configureChildCmd(_ *exec.Cmd) {}
