//go:build !windows

package tray

import "github.com/butageek/linkport/internal/portal"

type Handle struct{}

func Spawn(_ *portal.ServerState) *Handle { return &Handle{} }
func (*Handle) Stop()                     {}
func RestartRequested() bool              { return false }
