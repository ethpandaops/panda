#!/usr/bin/env bash
set -euo pipefail

IMAGE="${1:?usage: test-entrypoint-uid.sh <image>}"

read -r -d '' PROBE <<'EOF' || true
set -e
owner="$1"
rm -rf /home/panda/.config
if [ "$owner" != "none" ]; then
  mkdir -p /home/panda/.config/panda/credentials
  echo '{"t":1}' > /home/panda/.config/panda/credentials/credentials.json
  chmod 0600 /home/panda/.config/panda/credentials/credentials.json
  chown -R "$owner" /home/panda/.config/panda/credentials
  chown root:root /home/panda/.config /home/panda/.config/panda
fi
/usr/local/bin/docker-entrypoint.sh sh -c '
  d="$HOME/.config/panda/credentials"
  f="$d/credentials.json"
  if [ -f "$f" ] && cat "$f" >/dev/null 2>&1; then read=ok; else read=na; fi
  mkdir -p "$d" && chmod 0700 "$d"
  tmp=$(mktemp "$d/.cred-XXXXXX")
  echo "{\"t\":2}" > "$tmp" && chmod 0600 "$tmp" && mv "$tmp" "$f"
  echo "RESULT uid=$(id -u) read=$read wrote=$(stat -c %u "$f")"
'
EOF

fail=0
for case in \
  "1010:1010 1010 ok 1010" \
  "1000:1000 1000 ok 1000" \
  "0:0 0 ok 0" \
  "none 1000 na 1000"; do
  # shellcheck disable=SC2086
  set -- $case
  owner="$1"; want="RESULT uid=$2 read=$3 wrote=$4"
  out=$(docker run --rm --entrypoint sh "$IMAGE" -c "$PROBE" _ "$owner")
  line=$(printf '%s\n' "$out" | grep '^RESULT ' || true)
  if [ "$line" = "$want" ]; then
    echo "PASS  creds=$owner -> $line"
  else
    echo "FAIL  creds=$owner -> want '$want', got '$line'"
    fail=1
  fi
done

neg=$(docker run --rm --entrypoint sh "$IMAGE" -c '
  mkdir -p /home/panda/.config/panda/credentials
  chown -R 1:1 /home/panda/.config/panda/credentials
  /usr/local/bin/docker-entrypoint.sh true >/dev/null 2>&1 && echo EXIT0 || echo EXITNZ
') || true
if [ "$neg" = "EXITNZ" ]; then
  echo "PASS  creds=1:1 (collision) -> entrypoint exited non-zero"
else
  echo "FAIL  creds=1:1 (collision) -> expected non-zero exit, got '$neg'"
  fail=1
fi

if [ "$fail" = "0" ]; then
  echo "entrypoint UID matrix passed"
else
  echo "entrypoint UID matrix FAILED"
  exit 1
fi
