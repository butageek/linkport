package main

import (
	"net"
	"os"
	"runtime"
	"strconv"
	"strings"
	"time"

	"github.com/butageek/linkport/internal/open"
	"github.com/butageek/linkport/internal/paths"
	"github.com/butageek/linkport/internal/portal"
	"github.com/butageek/linkport/internal/tray"
	"github.com/butageek/linkport/internal/win"
)

// Entry point for linkport.exe (built with -H=windowsgui on Windows so no
// console window ever flashes):
//   - linkport.exe "<url>"  -> OS-facing URL handler: route, launch browser, exit
//   - linkport.exe serve    -> start the portal + tray daemon (login auto-start)
//   - linkport.exe          -> start the daemon, or open the portal if already running
//   - linkport.exe restart  -> internal: wait for previous port release, then serve
func main() {
	arg := ""
	if len(os.Args) > 1 {
		arg = strings.TrimSpace(os.Args[1])
	}

	switch arg {
	case "", "serve":
		startDaemon()
	case "restart":
		waitPortFree(configuredPort(), 6*time.Second)
		startDaemon()
	default:
		_ = open.OpenURL(arg)
	}
}

func configuredPort() uint16 {
	p := paths.LoadOrDefault().Portal.Port
	if p == 0 {
		return 14200
	}
	return p
}

func waitPortFree(port uint16, maxWait time.Duration) {
	addr := "127.0.0.1:" + strconv.Itoa(int(port))
	deadline := time.Now().Add(maxWait)
	for time.Now().Before(deadline) {
		conn, err := net.DialTimeout("tcp", addr, 150*time.Millisecond)
		if err != nil {
			return
		}
		_ = conn.Close()
		time.Sleep(100 * time.Millisecond)
	}
}

func startDaemon() {
	port := configuredPort()
	if portal.IsLinkportDaemon(port) {
		if runtime.GOOS == "windows" {
			if moved := open.HealWindowsRegistration(); moved {
				if exe := open.MainBinaryPath(); exe != "" {
					_ = win.RefreshStartMenuShortcut(exe)
				}
			}
		}
		if tok, err := paths.EnsureToken(); err == nil {
			portal.OpenPortalURL(port, tok)
		}
		return
	}

	_ = portal.Serve(0, false, func(st *portal.ServerState) func() {
		h := tray.Spawn(st)
		return h.Stop
	})

	if tray.RestartRequested() {
		spawnRestartSelf()
	}
}
