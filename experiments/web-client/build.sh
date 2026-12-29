#!/usr/bin/env bash
set -euo pipefail
cd "$(dirname "$0")"
export GOWORK=off

# Preserve the tested Go source, not a second copy of internal/ or a moving main.
base=8180899bc6e7fc25e77eb85fa175d5e6c44af225
repo=$(git rev-parse --show-toplevel)
if ! git -C "$repo" cat-file -e "$base^{commit}" 2>/dev/null; then
  echo "Missing Tubo lab baseline $base. Fetch full Git history before building." >&2
  exit 1
fi
core=$(mktemp -d "$PWD/_snapshot.XXXXXXXX")
trap 'rm -rf -- "$core"' EXIT
git -C "$repo" archive "$base" go.mod go.sum internal | tar -x -C "$core"
mkdir -p dist bin "$core/cmd/lab/site" "$core/cmd/browser"
cp lab/main.go lab/site.go "$core/cmd/lab/"
cp lab/site/* "$core/cmd/lab/site/"
cp lab/adapter.go "$core/internal/runtime/browser_lab.go"
cp browser/main.go "$core/cmd/browser/"

# Serve the unmodified Playwright HTML viewer with synthetic, offline test data.
PLAYWRIGHT_HTML_OPEN=never PLAYWRIGHT_HTML_DO_NOT_INLINE_ASSETS=1 \
 PLAYWRIGHT_HTML_NO_SNIPPETS=1 PLAYWRIGHT_HTML_OUTPUT_DIR="$core/cmd/lab/site/report" \
 node_modules/.bin/playwright test fixture/assets.spec.mjs --workers=1 --reporter=html --output=bin/test-results
cp "$(cd "$core" && go env GOROOT)/lib/wasm/wasm_exec.js" dist/
(cd "$core" && go build -trimpath -o ../bin/lab ./cmd/lab)
if [[ ${1:-} == --oripi ]]; then
  (cd "$core" && GOOS=linux GOARCH=amd64 CGO_ENABLED=0 go build -trimpath -o ../bin/lab-linux ./cmd/lab)
fi
(cd "$core" && GOOS=js GOARCH=wasm go build -trimpath -ldflags='-s -w' -o ../dist/tubo.wasm ./cmd/browser)
node_modules/.bin/esbuild browser/client.js --bundle --format=esm --minify --outfile=dist/client.js
cp browser/index.html browser/sw.js browser/bridge.js dist/
