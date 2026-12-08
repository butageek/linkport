#!/usr/bin/env bash
# Full release build of the Windows binaries (pure Go CGO_ENABLED=0 + Vite SPA):
#   dist/windows-amd64/linkport.exe      (GUI subsystem, embedded SPA + .ico)
#   dist/windows-amd64/linkport-cli.exe  (console CLI, embedded SPA + .ico)
set -euo pipefail
cd "$(dirname "$0")/.."

VERSION=$(grep -m1 'var Version' internal/version/version.go | sed 's/.*"\(.*\)"/\1/')
OUT_DIR="dist/windows-amd64"
mkdir -p "$OUT_DIR"

echo "==> Building frontend (Vite -> internal/portal/dist)"
( cd frontend
  [ -f package-lock.json ] && npm ci || npm install
  npm run build
)

cleanup_syso() {
  rm -f cmd/linkport/rsrc_windows_amd64.syso cmd/linkport-cli/rsrc_windows_amd64.syso
}
trap cleanup_syso EXIT

echo "==> Generating Windows icon resources (.syso)"
go run ./scripts/gen_winres.go -ico resources/icon.ico -arch amd64 -out cmd/linkport/rsrc_windows_amd64.syso
cp cmd/linkport/rsrc_windows_amd64.syso cmd/linkport-cli/rsrc_windows_amd64.syso

echo "==> Building linkport.exe ($VERSION, windows/amd64)"
CGO_ENABLED=0 GOOS=windows GOARCH=amd64 go build \
  -trimpath \
  -tags embed_portal \
  -ldflags "-s -w -H=windowsgui -X github.com/butageek/linkport/internal/version.Version=$VERSION" \
  -o "$OUT_DIR/linkport.exe" \
  ./cmd/linkport

echo "==> Building linkport-cli.exe ($VERSION, windows/amd64)"
CGO_ENABLED=0 GOOS=windows GOARCH=amd64 go build \
  -trimpath \
  -tags embed_portal \
  -ldflags "-s -w -X github.com/butageek/linkport/internal/version.Version=$VERSION" \
  -o "$OUT_DIR/linkport-cli.exe" \
  ./cmd/linkport-cli

echo
echo "Done: $OUT_DIR/linkport.exe and $OUT_DIR/linkport-cli.exe"
