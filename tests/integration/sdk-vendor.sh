#!/usr/bin/env bash
# No arguments: test the checkout. With a release tag: use only the published
# Go module, with no workspace, checkout replacement or pre-existing go.sum.
set -euo pipefail
root=$(cd "$(dirname "$0")/../.." && pwd)
work=$(mktemp -d)
trap 'rm -rf "$work"' EXIT
export GOWORK=off
# Keep the toolchain selected by the repository even outside its go.mod.
toolchain=$(cd "$root" && go env GOROOT)
export PATH="$toolchain/bin:$PATH" GOTOOLCHAIN=local
cd "$work"
go mod init example.com/sdk-consumer
# Exercise the same public API as the in-tree test, outside Tubo's internal boundary.
cp "$root/sdk/sdk_test.go" .
module=github.com/origama/tubo
if [[ $# == 0 ]]; then
    cp "$root/go.sum" .
    go mod edit -require="$module@v0.0.0" -replace="$module=$root"
else
    go get "$module/sdk@$1"
fi
go mod tidy
if [[ $# != 0 ]]; then
    [[ $(go list -m -f '{{if not .Replace}}{{.Version}}{{end}}' "$module") == "$1" ]]
fi
go mod vendor
test -s "vendor/$module/internal/reachability/bundle/production_bundle.bin"
GOPROXY=off go test -mod=vendor -count=1 -run '^TestJourneyAInProcess$' .
