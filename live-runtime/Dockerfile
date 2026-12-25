# Warm stateful live strategy runtime (Redis Pub/Sub ticks -> in-memory Luau VM -> Redis Stream signals).
# Build context: repository root (needs both `proto/` and `live-runtime/`).
FROM rust:1.100-bookworm AS builder
WORKDIR /src
RUN apt-get update \
    && apt-get install -y --no-install-recommends g++ cmake pkg-config ca-certificates \
    && rm -rf /var/lib/apt/lists/*
COPY proto/ ./proto/
COPY live-runtime/ ./live-runtime/
WORKDIR /src/live-runtime
ARG APP_VERSION=dev
ARG APP_COMMIT=
ARG APP_BUILT_AT=
ENV APP_VERSION=$APP_VERSION APP_COMMIT=$APP_COMMIT APP_BUILT_AT=$APP_BUILT_AT
RUN cargo build --release --bin live-runtime

FROM debian:bookworm-slim
RUN apt-get update \
    && apt-get install -y --no-install-recommends ca-certificates tzdata libstdc++6 \
    && rm -rf /var/lib/apt/lists/* \
    && useradd -r -u 10001 -m runtime
COPY --from=builder /src/live-runtime/target/release/live-runtime /usr/local/bin/live-runtime
USER runtime
EXPOSE 8093
ENTRYPOINT ["/usr/local/bin/live-runtime"]
