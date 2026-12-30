# syntax=docker/dockerfile:1
FROM node:22-alpine AS web
WORKDIR /app/web
COPY web/package.json web/package-lock.json ./
RUN npm ci
COPY web/ ./
RUN npm run build

FROM rust:1.85-bookworm AS capture-helper-build
RUN dpkg --add-architecture arm64 && \
    apt-get update && \
    apt-get install -y --no-install-recommends \
      pkg-config clang libclang-dev \
      libx264-dev libwayland-dev libx11-dev \
      gcc-aarch64-linux-gnu libc6-dev-arm64-cross libx264-dev:arm64 && \
    rm -rf /var/lib/apt/lists/*
RUN rustup target add aarch64-unknown-linux-gnu
WORKDIR /src/capture-helper
COPY capture-helper/ ./
RUN cargo build --release --locked && \
    PKG_CONFIG_ALLOW_CROSS=1 \
    PKG_CONFIG_LIBDIR=/usr/lib/aarch64-linux-gnu/pkgconfig:/usr/share/pkgconfig \
    CARGO_TARGET_AARCH64_UNKNOWN_LINUX_GNU_LINKER=aarch64-linux-gnu-gcc \
    cargo build --release --locked --target aarch64-unknown-linux-gnu && \
    mkdir -p /out && \
    cp target/release/server-bridge-capture /out/server-bridge-capture-linux-amd64 && \
    cp target/aarch64-unknown-linux-gnu/release/server-bridge-capture /out/server-bridge-capture-linux-arm64

FROM scratch AS capture-helper
COPY --from=capture-helper-build /out/ /

FROM golang:1.26-alpine AS build
WORKDIR /src
COPY go.mod go.sum ./
RUN go mod download
COPY . .
# Native capture helpers are embedded per agent architecture; legacy
# wf-recorder/ffmpeg stays as the runtime fallback when the helper cannot run.
COPY --from=capture-helper-build /out/ internal/agent/helper/
# Prebuild the agent for common boards; embedded and served at /download/...
# so `curl DOMAIN/install.sh` is fully self-hosted.
RUN mkdir -p internal/server/downloads && \
    GOOS=linux GOARCH=amd64 CGO_ENABLED=0 go build -trimpath -ldflags="-s -w" -o internal/server/downloads/server-bridge-linux-amd64 ./cmd/server-bridge && \
    GOOS=linux GOARCH=arm64 CGO_ENABLED=0 go build -trimpath -ldflags="-s -w" -o internal/server/downloads/server-bridge-linux-arm64 ./cmd/server-bridge && \
    GOOS=linux GOARCH=arm GOARM=7 CGO_ENABLED=0 go build -trimpath -ldflags="-s -w" -o internal/server/downloads/server-bridge-linux-armv7 ./cmd/server-bridge && \
    cd internal/server/downloads && sha256sum server-bridge-linux-* > SHA256SUMS
RUN CGO_ENABLED=0 go build -trimpath -ldflags="-s -w" -o /out/server-bridge ./cmd/server-bridge

FROM alpine:3.21
RUN apk add --no-cache ca-certificates
COPY --from=build /out/server-bridge /usr/local/bin/server-bridge
COPY --from=web /app/web/dist /srv/web
COPY install.sh /srv/web/install.sh
COPY installer /srv/web/installer
ENV ADDR=:8082 WEB_DIR=/srv/web
EXPOSE 8082
ENTRYPOINT ["server-bridge", "server"]
