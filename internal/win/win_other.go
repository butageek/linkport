//go:build !windows

package win

import "errors"

var errWindowsOnly = errors.New("Windows integration is only available on Windows")

func Register(string) error                     { return errWindowsOnly }
func Unregister() error                         { return errWindowsOnly }
func IsRegistered() bool                        { return false }
func RegisteredHandler() string                 { return "" }
func HandlerOK() bool                           { return true }
func RepairHandler(string) error                { return errWindowsOnly }
func DiscoverBrowsers() []DiscoveredBrowser     { return nil }
func SystemDefaultExe() string                  { return "" }
func EnableAutoStart(string) error              { return errWindowsOnly }
func DisableAutoStart() error                   { return errWindowsOnly }
func IsAutoStartEnabled() bool                  { return false }
func RepairStaleAutoStart(string) (bool, error) { return false, nil }
func EnsureStartMenuShortcut(string) error      { return nil }
func RefreshStartMenuShortcut(string) error     { return nil }
func PowershellExe() string                     { return "powershell.exe" }
