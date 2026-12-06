# syntax=docker/dockerfile:1
# Laravel Go — single-binary runtime image.
#
# Build context: your application directory (the one with go.mod and package.json).
#   docker build -f Dockerfile.go -t app-go .
#
# Stage 1 builds the Vite bundle, stage 2 compiles the application,
# stage 3 is a scratch image: one static executable, assets, empty storage.

ARG NODE_VERSION=24
ARG GO_VERSION=1.27.4

# ---- frontend assets -------------------------------------------------------
FROM node:${NODE_VERSION}-bookworm-slim AS assets
WORKDIR /src
COPY package.json package-lock.json ./
RUN npm ci --no-audit --no-fund
COPY . .
RUN npm run build

# ---- application -----------------------------------------------------------
FROM golang:${GO_VERSION}-bookworm AS build
WORKDIR /src
# Dependency layer first so source edits do not re-download modules.
COPY go.mod go.sum ./
RUN go mod download
COPY . .
# Reuse the bundle built in the asset stage instead of rebuilding it here.
COPY --from=assets /src/public/build ./public/build

# CGO is off: the SQLite driver is pure Go, and pgx/mysql are pure Go too.
RUN CGO_ENABLED=0 GOOS=linux go build -trimpath -ldflags="-s -w" -o /out/app .

# Directories the framework reads/writes at runtime (public/, storage/).
# The binary already embeds views, migrations and seeders.
RUN mkdir -p \
      /out/storage/app/public \
      /out/storage/app/private \
      /out/storage/framework/cache/data \
      /out/storage/framework/sessions \
      /out/storage/framework/views \
      /out/storage/logs \
    && chown -R 65532:65532 /out/storage

# ---- runtime ---------------------------------------------------------------
FROM scratch

WORKDIR /app

# One executable: HTTP server, queue worker, scheduler, console.
COPY --from=build /out/app /app/app
# Static assets served by the framework (or move these to a CDN).
COPY --from=assets /src/public /app/public
# Empty, writable storage. Only needed for logs/local uploads; with S3 and
# stdout logs you can mount a tmpfs here instead.
COPY --from=build /out/storage /app/storage
# Certificate bundle: scratch has none (needed for HTTPS calls to APIs/S3/mail).
COPY --from=build /etc/ssl/certs/ca-certificates.crt /etc/ssl/certs/ca-certificates.crt

ENV APP_BASE_PATH=/app \
    SERVER_HOST=0.0.0.0 \
    SERVER_PORT=8000

EXPOSE 8000

# Non-root (numeric user; scratch has no /etc/passwd).
USER 65532:65532

# The role is chosen by the argument:
#   /app/app                      -> web server
#   /app/app queue:work           -> queue worker
#   /app/app schedule:work        -> scheduler (cron schedule:run in production)
#   /app/app migrate --force      -> migrations
ENTRYPOINT ["/app/app"]
