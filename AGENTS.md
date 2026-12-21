# AGENTS.md

Working notes for AI coding agents (and humans) contributing to Linkport.
Read this before building or editing anything.

## What this is

Linkport is a rule-based browser router for Windows built in **pure Go
(`CGO_ENABLED=0`)** with an embedded **Vite + React 19 + Tailwind v4 +
shadcn/ui** web portal served over `127.0.0.1` (token-gated) and a pure-Go
Win32 system tray (`Shell_NotifyIconW`). One Go module produces two Windows
binaries (`linkport.exe` and `linkport-cli.exe`).

## Development environment

Development targets **Linux or WSL** (Windows binaries cross-compile with
`CGO_ENABLED=0`); building directly on Windows works too.

- Toolchain: **Go 1.24+**, **Node 20+/npm** (for `frontend/`), **Python 3**
  (zip packaging & icon generation). Pure-Go cross-compilation (`CGO_ENABLED=0`,
  no C compiler required).
- Agents: ensure `go` is on `PATH` (e.g. `~/.local/go/bin` or `/usr/local/go/bin`).

## Commands

```bash
go test -race ./...                                    # unit tests
go vet ./...                                           # host vet
CGO_ENABLED=0 GOOS=windows GOARCH=amd64 go vet ./...   # validates windows-tagged files
gofmt -w .                                             # repo is kept gofmt-clean
(cd frontend && npm run build)                         # typecheck + Vite build -> internal/portal/dist
./scripts/build.sh                                     # frontend + .syso icons + dist/windows-amd64/*.exe
./scripts/package.sh                                   # build + dist/linkport-<ver>-win64.zip
# on Windows, with a local build:
powershell -ExecutionPolicy Bypass -File tools\install.ps1 -BinDir .\dist\windows-amd64
```

## Release discipline (for AI agents and humans)

- Everyday pushes are for **preservation only** and deliberately trigger no
  workflows (see `ci.yml`). NEVER push a version tag unless the user asks for
  a release ("release", "cut a version", "ship 0.6.0").
- On a release request: confirm or propose the version, bump `Version` in
  `internal/version/version.go` **and** `version` in `frontend/package.json`,
  commit, `git pull --rebase origin main` first, tag `vX.Y.Z`, push branch +
  tag, then watch `release.yml` and verify the published release + zip (the
  title is the bare tag); polish notes with `gh release edit vX.Y.Z --notes-file …`.
- "Run CI" means: `gh workflow run CI` (no release).

CI (`.github/workflows/ci.yml`) runs `gofmt`, `go test -race ./...`, Linux &
Windows `go vet`, and `./scripts/build.sh` **on demand** (`gh workflow run CI`)
and on every PR. Pushing a version tag (`v*`) triggers
`.github/workflows/release.yml`: tests + `package.sh` + `SHA256SUMS.txt` +
GitHub Release. The installer and in-app updater fetch `linkport-*-win64.zip`
from `releases/latest` — keep the zip name pattern `package.sh` produces.

## Windows integration state (all HKCU, no admin)

`<install>` is `%LOCALAPPDATA%\Programs\Linkport` for the one-liner install.
Once moved, registration is repointed **in place** — never re-created — by
`tools/install.ps1` and `open.HealWindowsRegistration()` so Windows' hashed
`UserChoice` survives.

| Purpose | Key / mechanism | Value shape |
|---|---|---|
| URL handler (ProgId) | `Software\Classes\Linkport.URL\shell\open\command` | `"<install>\linkport.exe" "%1"` |
| Entry icons | `…\Linkport.URL\DefaultIcon` + `…\StartMenuInternet\Linkport\DefaultIcon` | `<install>\linkport.exe,0` (embedded via `scripts/gen_winres.go`) |
| Browser candidate | `Software\Clients\StartMenuInternet\Linkport\…` (+ `RegisteredApplications`) | capabilities + URLAssociations http/https |
| Default-browser choice | `…\UrlAssociations\{http,https}\UserChoice` | `Linkport.URL` (user sets via Settings; apps cannot) |
| Login auto-start | `Software\Microsoft\Windows\CurrentVersion\Run\Linkport` | `"<install>\linkport.exe" serve` |
| Start-menu entry | `%APPDATA%\Microsoft\Windows\Start Menu\Programs\Linkport.lnk` | target `linkport.exe serve`; daemon recreates if missing |

## In-app updates & installer

Pattern: **the official installer (`tools/install.ps1`) is the upgrader**, and
the portal/tray "Install update" action runs it.

- `tools/install.ps1` installs to `%LOCALAPPDATA%\Programs\Linkport` (or a
  custom `-InstallDir`), runs `linkport-cli stop` (which probes `/api/ping`
  before POSTing `/api/quit` with the bearer token so the token never leaks to
  an unrelated listener and the tray removes its icon via `NIM_DELETE` — zero
  ghost icon), replaces both exes, refreshes the Start Menu shortcut / PATH /
  HKCU registration in place, and relaunches `linkport.exe serve`. The in-app
  updater enables TLS 1.2 before downloading `install.ps1` on PowerShell 5.1
  and passes `-InstallDir` for the running executable's directory.
- `tools/uninstall.ps1` reverses it and keeps `%APPDATA%\linkport` unless
  `-PurgeData`.
- PowerShell 5.1 gotchas documented in `tools/install.ps1` still apply: no
  `irm | iex` with `param()` on PS 5.1, canonicalize 8.3 short paths, use
  `Start-Process -Wait -PassThru` for `linkport-cli`.

## Runtime state

`%APPDATA%\linkport` (Windows) / `~/.config/linkport` (Linux):

- `config.toml` — browsers + ordered rules (atomic replace via `MoveFileExW` on Windows; backward-compatible with v0.5.x configs)
- `token` — 24-byte random hex bearer token (mode `0600` on Unix)
- `events.jsonl` — append-only history of every routed URL + errors (auto-compacts >2 MiB → 2,000 newest; **primary debugging tool**)
- `paused.flag` — presence = routing paused (hot path sends everything to `default_browser`)
- `update.log` — transcript of the last in-place update started by the daemon

## Architecture map

- `cmd/linkport` — GUI-subsystem (`-H=windowsgui`) entry point: URL args run
  `open.OpenURL(arg)` and exit immediately (daemon-independent); `serve` or no
  args runs the portal + tray daemon (or opens the portal if already running);
  `restart` waits for port release before serving.
- `cmd/linkport-cli` — console CLI: `init`, `open`, `serve`, `test`,
  `register`, `unregister`, `browsers`, `stop`, `portal-url`, `version`.
- `internal/core` — pure Go, zero OS deps: `config.go`, `engine.go`,
  `rules_audit.go`, `launcher.go`, `event.go`, atomic replace (`replace_*.go`).
- `internal/redirect` — headers-only 3xx redirect follower (max 5 hops, 5s
  timeout, browser UA) with pinned-IP SSRF/DNS-rebinding guard and
  private/reserved/NAT64 IP filtering.
- `internal/win` — Windows HKCU registry, browser discovery, `UserChoice`
  default detection, `Run` auto-start, and Start Menu `.lnk` behind
  `//go:build windows` with `!windows` stubs.
- `internal/open` — daemon-independent hot path (`OpenURL`, `Decide`,
  `LaunchBrowser`, `HealWindowsRegistration`).
- `internal/update` — GitHub `releases/latest` check, strict 3-part semver,
  tray labels, and hidden PowerShell installer spawn.
- `internal/service` — application controller shared by portal and tray
  (serializes `GetConfig`/`SaveConfig` with `configMu`).
- `internal/portal` — Go stdlib `net/http` server on `127.0.0.1`, DNS-rebinding
  `Host` check, constant-time Bearer token auth, `//go:embed all:dist` (behind
  `//go:build embed_portal`), and `RequestQuit` / `OpenPortalURL`.
- `internal/tray` — pure-Go Win32 `Shell_NotifyIconW` tray + native popup menu
  (rebuilt dynamically on right-click, recovers on `TaskbarCreated`, zero CGO)
  with `!windows` stubs.
- `frontend/` — Vite + React 19 + Tailwind v4 + shadcn/ui SPA (builds directly
  into `internal/portal/dist/`).
- `scripts/gen_winres.go` — pure-Go COFF `.syso` resource generator embedding
  `resources/icon.ico` into Windows binaries (`CGO_ENABLED=0`).

## Verification checklist for changes

1. `gofmt -l .` (must be empty)
2. `go test -race ./...`
3. `go vet ./...` and `CGO_ENABLED=0 GOOS=windows GOARCH=amd64 go vet ./...`
4. `./scripts/package.sh` (builds Vite SPA + both Windows exes with embedded
   icons + `dist/linkport-<ver>-win64.zip`)
5. On Windows: test `tools\install.ps1 -BinDir .\dist\windows-amd64`, verify
   tray left-click/right-click/pause icon swap, `linkport-cli.exe test "<url>"`,
   and `linkport-cli.exe stop`.
