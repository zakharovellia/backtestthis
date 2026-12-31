# Unified Rust runtime binary: `runtime indicator` | `runtime backtest` | `runtime live`.
# Build context: repository root (needs both `proto/` and `runtime/`).
FROM rust:1.100-bookworm AS builder
WORKDIR /src
RUN apt-get update \
    && apt-get install -y --no-install-recommends g++ cmake pkg-config ca-certificates \
    && rm -rf /var/lib/apt/lists/*
COPY proto/ ./proto/
COPY runtime/ ./runtime/
WORKDIR /src/runtime
ARG APP_VERSION=dev
ARG APP_COMMIT=
ARG APP_BUILT_AT=
ENV APP_VERSION=$APP_VERSION APP_COMMIT=$APP_COMMIT APP_BUILT_AT=$APP_BUILT_AT
RUN cargo build --release --bin runtime

FROM debian:bookworm-slim
RUN apt-get update \
    && apt-get install -y --no-install-recommends ca-certificates tzdata libstdc++6 \
    && rm -rf /var/lib/apt/lists/* \
    && useradd -r -u 10001 -m runtime
COPY --from=builder /src/runtime/target/release/runtime /usr/local/bin/runtime
USER runtime
EXPOSE 50051 8093
ENTRYPOINT ["/usr/local/bin/runtime"]
