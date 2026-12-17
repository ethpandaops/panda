FROM alpine:3.24@sha256:294b683cb724975bec92580e1e685676bd4b50bda910ddb8c51d4cabeaec77e6

RUN apk add --no-cache ca-certificates tzdata su-exec shadow

RUN addgroup -g 1000 panda && \
    adduser -u 1000 -G panda -D panda

ARG TARGETPLATFORM
COPY ${TARGETPLATFORM}/panda-server /usr/local/bin/panda-server

RUN mkdir -p /data/cache && chown panda:panda /data/cache

COPY docker-entrypoint.sh /usr/local/bin/docker-entrypoint.sh

ENV PANDA_SERVER_DEFAULT_HOST=0.0.0.0

EXPOSE 2480

HEALTHCHECK --interval=30s --timeout=3s --start-period=5s --retries=3 \
    CMD wget --no-verbose --tries=1 --spider http://localhost:2480/health || exit 1

ENTRYPOINT ["docker-entrypoint.sh"]
CMD ["panda-server", "serve"]
