# API Dockerfile
FROM golang:1.25-bookworm AS builder

# Install build dependencies for SQLite (requires CGO)
RUN sed -i 's|http://deb.debian.org|https://deb.debian.org|g' /etc/apt/sources.list.d/debian.sources \
    && apt-get update && apt-get install -y --no-install-recommends gcc libsqlite3-dev \
    && rm -rf /var/lib/apt/lists/*

WORKDIR /workspace

# Copy engine module first (required for replace directive)
COPY engine/go.mod engine/go.sum ./engine/
COPY engine/pkg/ ./engine/pkg/
COPY engine/cmd/ ./engine/cmd/
COPY engine/internal/ ./engine/internal/
COPY engine/config/ ./engine/config/

# Preserve the sibling module layout used by replace ../engine.
COPY apiserver/go.mod apiserver/go.sum ./apiserver/

RUN cd /workspace/apiserver && GOTOOLCHAIN=auto go mod download

COPY apiserver/cmd/ ./apiserver/cmd/
COPY apiserver/pkg/ ./apiserver/pkg/
COPY apiserver/config/ ./apiserver/config/
COPY apiserver/openapi/ ./apiserver/openapi/

# Build with CGO enabled for SQLite support (use host arch for CGO compatibility)
RUN cd /workspace/apiserver && GOTOOLCHAIN=auto CGO_ENABLED=1 GOOS=linux go build -a -o api ./cmd/server

FROM debian:bookworm-slim
# Bootstrap HTTPS apt trust, then install SQLite runtime libraries.
COPY --from=builder /etc/ssl/certs/ca-certificates.crt /etc/ssl/certs/ca-certificates.crt
RUN sed -i 's|http://deb.debian.org|https://deb.debian.org|g' /etc/apt/sources.list.d/debian.sources \
    && apt-get update && apt-get install -y --no-install-recommends ca-certificates libsqlite3-0 \
    && rm -rf /var/lib/apt/lists/*
# Create non-root user and group for running the application
RUN addgroup --system --gid 65532 nonroot && adduser --system --uid 65532 --gid 65532 nonroot
WORKDIR /app
COPY --from=builder /workspace/apiserver/api .
COPY --from=builder /workspace/apiserver/config/ ./config/
# Ensure /data volume is writable by the non-root user
RUN mkdir -p /data && chown 65532:65532 /data
# Run as non-root user
USER 65532:65532

EXPOSE 8080

ENTRYPOINT ["/app/api"]
