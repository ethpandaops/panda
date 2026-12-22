#!/bin/sh
set -e

CRED_DIR="/home/panda/.config/panda/credentials"
CRED_UID=1000
if [ -d "$CRED_DIR" ]; then
    CRED_UID=$(stat -c '%u' "$CRED_DIR" 2>/dev/null || echo 1000)
fi

if [ "$CRED_UID" = "0" ]; then
    export HOME=/home/panda
    exec "$@"
fi

if [ "$CRED_UID" != "1000" ]; then
    CRED_GID=$(stat -c '%g' "$CRED_DIR" 2>/dev/null || echo "$CRED_UID")
    if [ "$CRED_GID" != "1000" ] && ! getent group "$CRED_GID" >/dev/null 2>&1; then
        groupmod -g "$CRED_GID" panda 2>/dev/null || true
    fi
    usermod -u "$CRED_UID" panda 2>/dev/null || true

    if [ "$(id -u panda)" != "$CRED_UID" ]; then
        echo "docker-entrypoint: failed to run as credentials owner UID $CRED_UID" \
             "(panda is still UID $(id -u panda)); credentials would be unreadable." >&2
        exit 1
    fi
fi

PANDA_UID=$(id -u panda)
PANDA_GID=$(id -g panda)

for dir in /data/cache; do
    if [ -d "$dir" ] && [ "$(stat -c '%u' "$dir")" != "$PANDA_UID" ]; then
        chown "$PANDA_UID:$PANDA_GID" "$dir"
    fi
done

export HOME=/home/panda

if command -v su-exec >/dev/null 2>&1; then
    exec su-exec panda "$@"
elif command -v gosu >/dev/null 2>&1; then
    exec gosu panda "$@"
else
    exec "$@"
fi
