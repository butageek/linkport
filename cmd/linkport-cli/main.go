package main

import (
	"flag"
	"fmt"
	"os"

	"github.com/butageek/linkport/internal/core"
	"github.com/butageek/linkport/internal/open"
	"github.com/butageek/linkport/internal/paths"
	"github.com/butageek/linkport/internal/portal"
	"github.com/butageek/linkport/internal/tray"
	"github.com/butageek/linkport/internal/version"
	"github.com/butageek/linkport/internal/win"
)

func main() {
	if err := run(os.Args[1:]); err != nil {
		fmt.Fprintf(os.Stderr, "error: %v\n", err)
		os.Exit(1)
	}
}

func run(args []string) error {
	if len(args) == 0 {
		printUsage()
		return nil
	}
	switch args[0] {
	case "-h", "--help", "help":
		printUsage()
		return nil
	case "-V", "--version", "version":
		fmt.Printf("linkport-cli %s\n", version.Version)
		return nil
	case "init":
		p := paths.ConfigPath()
		if _, err := os.Stat(p); os.IsNotExist(err) {
			if err := core.SaveConfig(p, core.DefaultConfig()); err != nil {
				return fmt.Errorf("failed to write default config: %w", err)
			}
			fmt.Printf("created %s\n", p)
		} else {
			fmt.Println(p)
		}
		return nil
	case "open":
		if len(args) < 2 {
			return fmt.Errorf("usage: linkport-cli open <url>")
		}
		return open.OpenURL(args[1])
	case "serve":
		fs := flag.NewFlagSet("serve", flag.ContinueOnError)
		port := fs.Uint("port", 0, "override the portal port")
		openBrowser := fs.Bool("open", false, "open the portal in the browser after starting")
		if err := fs.Parse(args[1:]); err != nil {
			return err
		}
		return portal.Serve(uint16(*port), *openBrowser, func(st *portal.ServerState) func() {
			h := tray.Spawn(st)
			return h.Stop
		})
	case "register":
		handler := open.DefaultHandlerCommand()
		if err := win.Register(handler); err != nil {
			return err
		}
		fmt.Println("Registered Linkport as a browser candidate.")
		fmt.Printf("Handler: %s\n", handler)
		fmt.Println("Now open Windows Settings > Apps > Default apps > Linkport and")
		fmt.Println("set it as the default for HTTP and HTTPS.")
		return nil
	case "unregister":
		if err := win.Unregister(); err != nil {
			return err
		}
		fmt.Println("Unregistered.")
		return nil
	case "browsers":
		return open.ListBrowsers()
	case "test":
		if len(args) < 2 {
			return fmt.Errorf("usage: linkport-cli test <url>")
		}
		return open.TestURL(args[1])
	case "stop":
		outcome, err := portal.RequestQuit()
		if err != nil {
			return err
		}
		if outcome == portal.QuitStopped {
			fmt.Println("Linkport daemon stopped.")
		} else {
			fmt.Println("No Linkport daemon is running.")
		}
		return nil
	case "portal-url":
		tok, err := paths.EnsureToken()
		if err != nil {
			return err
		}
		port := paths.LoadOrDefault().Portal.Port
		if port == 0 {
			port = 14200
		}
		fmt.Printf("http://127.0.0.1:%d/?token=%s\n", port, tok)
		return nil
	default:
		return fmt.Errorf("unknown command %q (run `linkport-cli --help`)", args[0])
	}
}

func printUsage() {
	fmt.Printf(`linkport-cli %s — rule-based browser router with a web portal

Usage:
  linkport-cli <command> [args]

Commands:
  init          Create the default config file (if missing) and print its path
  open <url>    Route a URL through the rules and open it
  serve         Run the web portal daemon on localhost (--port, --open)
  register      Register Linkport as a default-browser candidate (Windows)
  unregister    Remove Linkport's default-browser registration (Windows)
  browsers      List configured browsers and browsers discovered on this system
  test <url>    Dry-run a URL through the rules and print the decision trace
  stop          Ask the running daemon to quit gracefully
  portal-url    Print the portal URL including the auth token
  version       Print version
`, version.Version)
}
