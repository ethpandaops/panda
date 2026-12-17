#!/usr/bin/env bash
set -euo pipefail

ALLOWLIST=()

go tool govulncheck ./... || true
echo "----------------------------------------"

json="$(go tool govulncheck -format json ./...)"

mapfile -t reachable < <(
  printf '%s' "$json" \
    | jq -r 'select(.finding != null and .finding.trace[0].function != null) | .finding.osv' \
    | sort -u
)

if [ "${#reachable[@]}" -eq 0 ]; then
  echo "govulncheck gate: no reachable vulnerabilities."
  exit 0
fi

echo "govulncheck gate: reachable advisories: ${reachable[*]}"

unexpected=()
for id in "${reachable[@]}"; do
  allowed=
  for a in "${ALLOWLIST[@]}"; do
    [ "$id" = "$a" ] && allowed=1 && break
  done
  [ -n "$allowed" ] || unexpected+=("$id")
done

if [ "${#unexpected[@]}" -gt 0 ]; then
  echo "::error::reachable vulnerabilities not in the allowlist: ${unexpected[*]}"
  echo "See the report above for call traces. Fix the vulnerability, or — only if"
  echo "it is genuinely unfixable and assessed — add it to ALLOWLIST in"
  echo "scripts/govulncheck.sh with a justification."
  exit 1
fi

echo "govulncheck gate: all ${#reachable[@]} reachable advisory(ies) are allowlisted (assessed, no usable fix)."
