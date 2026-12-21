# Linkport

[![License](https://img.shields.io/badge/license-MIT-blue)](LICENSE)
![Platform](https://img.shields.io/badge/platform-Windows%2010%2F11-0078d6)
![Language](https://img.shields.io/badge/built%20with-Go%20%2B%20Vite-00add8)

**Repo:** [github.com/butageek/linkport](https://github.com/butageek/linkport) · Issues and PRs welcome.

**Linkport** is a rule-based browser router for Windows with a local web portal
for managing the rules. Register it as your default browser and every link you
click — from email, Slack, PDFs, anywhere — is routed to the right browser or
browser profile based on rules you define, with zero configuration windows
getting in your way.

> Built in **pure Go (`CGO_ENABLED=0`)** + embedded **Vite / React / shadcn/ui**
> SPA: lightweight tray daemon, fast pure-Go cross-compilation, zero C
> toolchain required. See [AGENTS.md](AGENTS.md) for the full build, deploy,
> and debugging playbook.

## Install (Windows, no admin rights)

Open PowerShell 7 (`pwsh`) and paste — it downloads the latest release and
installs it to `%LOCALAPPDATA%\Programs\Linkport` (no admin rights, no UAC
prompt on upgrades, program files kept apart from your data in
`%APPDATA%\linkport`), adds a Start Menu shortcut and your user `PATH`,
registers Linkport as a browser candidate, and starts it:

```powershell
irm https://raw.githubusercontent.com/butageek/linkport/main/tools/install.ps1 | iex
```

The portal opens in your browser on the first run. Then make Linkport your
default browser — one click in Windows Settings, see
[below](#making-linkport-your-default-browser-windows).

**Upgrades use the exact same command** — it stops a running Linkport
(gracefully via `linkport-cli stop`, then forcefully if needed), replaces the
exes, and starts it again. Or let the app do it: Linkport checks GitHub for a
newer release when it starts, and the tray menu gets an **Install update** item
(Settings has the same button) that runs this installer for you. Nothing is
ever installed without your click.

Uninstall (keeps your rules and history — pass `-PurgeData` to delete those too):

```powershell
irm https://raw.githubusercontent.com/butageek/linkport/main/tools/uninstall.ps1 | iex
```

<details>
<summary>Still on Windows PowerShell 5.1 (the built-in <code>powershell.exe</code>)?</summary>

`iex` cannot run a script that declares parameters there, so download it and
run it as a file instead. Install:

```powershell
powershell -c "irm https://raw.githubusercontent.com/butageek/linkport/main/tools/install.ps1 -OutFile $env:TEMP\linkport-install.ps1; powershell -ExecutionPolicy Bypass -File $env:TEMP\linkport-install.ps1"
```

Uninstall (add `-PurgeData` to also delete `%APPDATA%\linkport`):

```powershell
powershell -c "irm https://raw.githubusercontent.com/butageek/linkport/main/tools/uninstall.ps1 -OutFile $env:TEMP\linkport-uninstall.ps1; powershell -ExecutionPolicy Bypass -File $env:TEMP\linkport-uninstall.ps1"
```

</details>

## How it works

```
link clicked (email, Slack, PDF, terminal…)
  → linkport.exe "<url>"   (GUI subsystem: no console flash; reads
  │                         config, matches rules, spawns browser, exits)
  → event appended to history    (best-effort, includes errors)
linkport.exe serve         (daemon: portal + tray, started at login)
  ├─ Go net/http API + embedded SPA on 127.0.0.1:14200 (token-gated)
  └─ pure-Go Win32 tray icon     (left click: portal; menu: toggles, quit)
```

Two binaries ship side by side:

- **`linkport.exe`** — GUI-subsystem main binary (no console window ever
  flashes): invoked with a URL as the OS-facing handler registered with
  Windows, with `serve` (login auto-start entry), or with no arguments
  (double-click / Start Menu — starts the daemon, or opens the portal if one is
  already running).
- **`linkport-cli.exe`** — console tool: `test` (dry-run a URL with the full
  decision trace), `open` (route and open from a terminal),
  `register`/`unregister`, `browsers`, `stop` (quit the daemon gracefully),
  `init`, `portal-url`, `serve` (dev mode with console logs), and `version`.

### Features

- **Rule engine** — ordered rules, first match wins. Each rule combines
  matchers with AND: host, plain-text URL contains, full-URL regex, scheme.
  Host matchers use cookie-domain semantics: `example.com` matches that host
  **and** all of its subdomains (`*.example.com` is an equivalent alias).
  Targets are browser IDs (optionally incognito/private), `block`, or `resolve`.
- **Redirect resolution** — rules with the `resolve` target mark
  tracker/shortener domains: their links are followed to the final destination
  (headers only, never page content, SSRF-protected with pinned-IP dialing
  against DNS rebinding and private/loopback/reserved/NAT64 ranges) and rules
  are re-evaluated against it.
- **Web portal** (Vite + React 19 + TypeScript + shadcn/ui + Tailwind v4,
  embedded via `embed.FS`): Dashboard with live dry-run trace + link history
  and one-click "+ from host" rule prefill, Rules editor with reorder/toggles
  and static **Clean up** audit (dead/duplicate/conflicting rules with
  one-click fix), Browsers page with Windows registry auto-detection, Settings
  with one-click registration and in-app updates (TLS 1.2 on PowerShell 5.1,
  upgrades custom install directories in place).
- **System tray** — pure-Go Win32 `Shell_NotifyIconW` (zero CGO, recovers on
  Explorer restart), left-click opens portal, right-click menu with **Copy
  portal URL**, **Start Linkport when I sign in**, **Pause routing** (grey icon
  swap), **Check for updates** / **Install update**, **Restart**, and **Quit**.
- **Localhost-only + token auth** — binds `127.0.0.1`, validates the `Host`
  header (DNS-rebinding protection), and requires a constant-time-checked
  bearer token.

## Repository layout

```
cmd/
├── linkport/        # GUI-subsystem main binary (-H=windowsgui)
└── linkport-cli/    # Console CLI (test, open, serve, register, stop, portal-url)
internal/
├── core/            # Pure Go: config model, rule engine, rules audit, launcher, JSONL log
├── redirect/        # Headers-only 3xx resolver with pinned-IP SSRF/DNS guard
├── paths/           # %APPDATA%\linkport paths, token, paused.flag
├── win/             # Windows HKCU registry, browser discovery, autostart, shortcut
├── open/            # Daemon-independent URL hot path + self-heal registration
├── update/          # GitHub releases/latest check, strict semver, install.ps1 runner
├── service/         # Application controller shared by portal and tray
├── portal/          # stdlib net/http API + embed.FS SPA + Host/Bearer middleware
└── tray/            # Pure-Go Win32 Shell_NotifyIconW tray + popup menu
frontend/            # Vite + React 19 + Tailwind v4 + shadcn/ui SPA
resources/           # Tray/app icon assets + quick-start.txt
scripts/             # build.sh, package.sh, gen_winres.go, gen_icon.py
tools/               # install.ps1 / uninstall.ps1
```

State lives in `%APPDATA%\linkport` (`~/.config/linkport` on Linux):
`config.toml` (rules & browsers), `token` (portal auth), `events.jsonl`
(history), `paused.flag` (pause toggle), `update.log` (last update transcript).

## Development

Requirements: Go 1.24+ and Node 20+/npm (pure-Go cross-compilation, no C compiler required).

```bash
# terminal 1 — portal daemon
go run ./cmd/linkport-cli serve

# terminal 2 — frontend with hot reload (proxies /api to :14200)
cd frontend && npm install && npm run dev   # http://localhost:5173
```

```bash
go test -race ./...                                    # unit tests
go vet ./... && CGO_ENABLED=0 GOOS=windows GOARCH=amd64 go vet ./...
./scripts/build.sh                                     # Vite + Windows exes
./scripts/package.sh                                   # dist/linkport-<ver>-win64.zip
```

## Making Linkport your default browser (Windows)

The installer registers Linkport as a browser candidate; the one step Windows
reserves for you by hand:

1. **Settings → Apps → Default apps → Linkport** → set default for HTTP and
   HTTPS. (Windows deliberately prevents apps from doing this
   programmatically.)
2. Enable **Start Linkport when I sign in** in the tray menu.

## Configuration

`%APPDATA%\linkport\config.toml` — edited atomically by the portal or by hand:

```toml
version = 1
default_browser = "firefox"
check_updates = true

[portal]
port = 14200

[browsers.work-chrome]
display_name = "Chrome — Work"
exe = 'C:/Program Files/Google/Chrome/Application/chrome.exe'
args = ["--profile-directory=Work", "{url}"]
incognito_args = ["--incognito", "{url}"]

[[rules]]
name = "google docs to work"
url_regex = "docs\\.google\\.com"
target = "work-chrome"

[[rules]]
name = "no trackers"
host_glob = "tracker.io"
target = "block"

[[rules]]
name = "email tracker"
host_glob = "track.smtpsendemail.com"
target = "resolve"
```

## Debugging

- `linkport-cli.exe test "<url>"` — dry-run printing the full decision trace.
- `%APPDATA%\linkport\events.jsonl` — every opened link with its outcome and
  any launch errors (also visible on the Dashboard).
- `%APPDATA%\linkport\update.log` — transcript of the last in-place update.
- Dashboard → "Try a URL" — same trace in the portal.

## Roadmap

- [ ] "Browser already running" heuristic
- [ ] Shift-to-choose override
- [ ] Code signing & winget manifest
- [ ] Linux support (`.desktop` + `xdg-settings`)

## License

MIT — see [LICENSE](LICENSE).
