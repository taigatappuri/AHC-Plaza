package distributed

// EmbeddedWorkerDockerfile はSSH自動セットアップ時にリモートへ転送してビルドする Dockerfile です。
// リモート側に転送した ahc-plaza バイナリを同梱します。
const EmbeddedWorkerDockerfile = `FROM rust:1.85-slim-bookworm AS pahcer-builder
RUN apt-get update && apt-get install -y --no-install-recommends \
    pkg-config libssl-dev ca-certificates \
    && rm -rf /var/lib/apt/lists/*
RUN cargo install pahcer --locked --version 0.3.1

FROM rust:1.85-slim-bookworm
RUN apt-get update && apt-get install -y --no-install-recommends \
    g++ make ca-certificates \
    && rm -rf /var/lib/apt/lists/*

COPY --from=pahcer-builder /usr/local/cargo/bin/pahcer /usr/local/bin/pahcer
COPY ahc-plaza /usr/local/bin/ahc-plaza
RUN chmod +x /usr/local/bin/ahc-plaza /usr/local/bin/pahcer

ENV AHC_PLAZA_WORKER_DATA_DIR=/data \
    AHC_PLAZA_WORKER_LISTEN=0.0.0.0:9090

VOLUME ["/data"]
EXPOSE 9090

ENTRYPOINT ["/usr/local/bin/ahc-plaza", "worker", "serve"]
`
