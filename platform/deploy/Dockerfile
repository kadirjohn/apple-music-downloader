# syntax=docker/dockerfile:1.7
# Multi-stage build: SPA -> Go binary -> distroless-style minimal runtime.

FROM node:22-alpine AS web
WORKDIR /web
# Dependency layers are cached independently of source changes.
COPY web/package.json web/package-lock.json ./
RUN npm ci --no-audit --no-fund
COPY web/ ./
RUN npm run build

FROM golang:1.27.5-alpine AS build
WORKDIR /src
RUN apk add --no-cache git
COPY go.mod go.sum ./
RUN go mod download
COPY . ./
# Build a static binary so the runtime image needs no libc.
RUN CGO_ENABLED=0 go build -trimpath -ldflags="-s -w -X main.version=${VERSION:-dev}" -o /out/platform ./cmd/platform

FROM gcr.io/distroless/static-debian12:nonroot
WORKDIR /app
COPY --from=build /out/platform /app/platform
COPY --from=web /web/dist /app/web-dist
ENV PLATFORM_LISTEN=0.0.0.0:8080 \
    PLATFORM_WEB_DIR=/app/web-dist \
    PLATFORM_DB_PATH=/var/lib/music-platform/platform.db \
    PLATFORM_TMP_DIR=/run/music-platform/staging \
    PLATFORM_BACKUP_DIR=/var/lib/music-platform/backups
# Non-root by default (distroless nonroot = uid 65532).
USER 65532:65532
EXPOSE 8080
ENTRYPOINT ["/app/platform"]
CMD ["serve"]
