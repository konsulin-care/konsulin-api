#!/bin/sh
# golangci-lint on the nested test/e2e module. The -c path is absolute because
# golangci resolves a relative -c against the repository root.
set -eu

root=$(CDPATH='' cd -- "$(dirname -- "$0")/../.." && pwd)
cd "$root/test/e2e" || exit 1
exec golangci-lint run -c "$root/.golangci.yml" ./...
