FROM --platform=$BUILDPLATFORM node:22.17.1-bookworm-slim AS web
WORKDIR /src/clients/docker
COPY clients/docker/package.json clients/docker/package-lock.json ./
RUN npm ci --no-audit --no-fund
COPY clients/docker/index.html clients/docker/vite.config.mjs ./
COPY clients/docker/public ./public
COPY clients/docker/src ./src
COPY clients/docker/tests ./tests
RUN npm run build

FROM --platform=$BUILDPLATFORM golang:1.25-alpine AS go-builder
ARG TARGETOS=linux
ARG TARGETARCH=amd64
ENV GOTOOLCHAIN=auto
WORKDIR /src/clients/core
COPY clients/core/go.mod clients/core/go.sum ./
RUN go mod download
COPY clients/core ./
RUN CGO_ENABLED=0 GOOS=${TARGETOS} GOARCH=${TARGETARCH} \
    go build -trimpath -ldflags "-s -w" -tags "with_gvisor" \
    -o /out/egresscope-gateway ./cmd/egresscope-gateway

FROM alpine:3.22.1
LABEL org.opencontainers.image.title="Egresscope" \
      org.opencontainers.image.description="Pure-Go unified Mihomo transparent gateway, Smart Routing engine, and multi-user web console" \
      org.opencontainers.image.source="https://github.com/Rhythmicc/Egresscope" \
      org.opencontainers.image.licenses="AGPL-3.0-or-later"

RUN apk add --no-cache ca-certificates tzdata \
    && adduser -D -u 10001 -h /home/egresscope egresscope \
    && mkdir -p /data /etc/mihomo /var/lib/egresscope-smart /app/static \
    && chown -R egresscope:egresscope /data

COPY --from=go-builder /out/egresscope-gateway /usr/local/bin/egresscope-gateway
COPY --from=web /src/clients/docker/dist/client /app/static

# Compatibility shim so legacy compose healthchecks calling `python -c ...` keep working seamlessly.
RUN printf '#!/bin/sh\nexec /usr/local/bin/egresscope-gateway -healthcheck\n' > /usr/local/bin/python \
    && chmod 0755 /usr/local/bin/egresscope-gateway /usr/local/bin/python \
    && ln -sf /usr/local/bin/python /usr/local/bin/python3

ENV EGRESSCOPE_STATIC_DIR=/app/static \
    EGRESSCOPE_DATA_DIR=/data \
    GOMEMLIMIT=180MiB

WORKDIR /app
EXPOSE 2086
HEALTHCHECK --interval=30s --timeout=5s --start-period=15s --retries=3 CMD ["/usr/local/bin/egresscope-gateway", "-healthcheck"]
ENTRYPOINT ["/usr/local/bin/egresscope-gateway"]
