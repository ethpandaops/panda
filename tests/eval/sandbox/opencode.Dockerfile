FROM node:22-slim

RUN apt-get update \
    && apt-get install -y --no-install-recommends ca-certificates curl jq \
    && rm -rf /var/lib/apt/lists/*

ARG OPENCODE_VERSION=1.15.0
RUN npm install -g opencode-ai@${OPENCODE_VERSION} \
    && OCDIR="$(npm root -g)/opencode-ai" \
    && if [ -f "$OCDIR/postinstall.mjs" ]; then node "$OCDIR/postinstall.mjs" || true; fi \
    && opencode --version

RUN mkdir -p /opt/pandabin && ln -sf /opt/pandabin/panda /usr/local/bin/panda

WORKDIR /work
ENTRYPOINT []
