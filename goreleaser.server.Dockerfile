FROM alpine:3.24@sha256:f59abe656b692d901e184be3445e084786602108599d2a51d229c0f5a48c71bf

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
