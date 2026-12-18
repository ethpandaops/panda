#!/usr/bin/env bash
set -euo pipefail

cd "$(dirname "$0")/.."

fail=0

if matches=$(git ls-files '*.go' | grep -E '(^|/|_)(helpers?|utils?|common|misc)\.go$'); then
  echo "generic file names are not allowed — name files after their domain:"
  echo "$matches" | sed 's/^/  /'
  fail=1
fi

if matches=$(git grep -nE '^package (helpers?|utils?|common|misc)$' -- '*.go'); then
  echo "generic package names are not allowed:"
  echo "$matches" | sed 's/^/  /'
  fail=1
fi

deps=$(go list -deps ./cmd/...)
if grep -qx testing <<<"$deps"; then
  echo "the binaries in cmd/ link the testing package; keep test-only packages out of production code. Importers:"
  go list -deps -f '{{.ImportPath}} {{join .Imports " "}}' ./cmd/... | awk '/ testing( |$)/ {print "  " $1}' | sort -u
  fail=1
fi

if matches=$(go list -deps ./pkg/server ./pkg/app ./pkg/config | grep -E '^github.com/ethpandaops/panda/pkg/hosted(/|$)'); then
  echo "pkg/server, pkg/app and pkg/config depend on hosted panda; cmd/server/cmd composes it and injects what they need:"
  echo "$matches" | sed 's/^/  /'
  fail=1
fi

if matches=$(go list -f '{{.ImportPath}} {{join .Imports " "}}' ./... |
  awk '/ github.com\/ethpandaops\/panda\/pkg\/grant( |$)/ {print $1}' |
  grep -vE '^github.com/ethpandaops/panda/(pkg/server|pkg/hosted(/.*)?|cmd/.*)$'); then
  echo "only pkg/server and pkg/hosted may read who a request acts for from pkg/grant; modules get it through module.Caller:"
  echo "$matches" | sed 's/^/  /'
  fail=1
fi

exit "$fail"
