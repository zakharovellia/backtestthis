# Single-worker async backtest runtime (1 process = 1 run slot; scale via Docker).
# Build context: repository root (needs both `proto/` and `backtest-runtime/`).
FROM rust:1.100-bookworm AS builder
WORKDIR /src
RUN apt-get update \
    && apt-get install -y --no-install-recommends g++ cmake pkg-config ca-certificates \
    && rm -rf /var/lib/apt/lists/*
COPY proto/ ./proto/
COPY backtest-runtime/ ./backtest-runtime/
WORKDIR /src/backtest-runtime
ARG APP_VERSION=dev
ARG APP_COMMIT=
ARG APP_BUILT_AT=
ENV APP_VERSION=$APP_VERSION APP_COMMIT=$APP_COMMIT APP_BUILT_AT=$APP_BUILT_AT
RUN cargo build --release --bin backtest-runtime

FROM debian:bookworm-slim
RUN apt-get update \
    && apt-get install -y --no-install-recommends ca-certificates tzdata libstdc++6 \
    && rm -rf /var/lib/apt/lists/* \
    && useradd -r -u 10001 -m runtime
COPY --from=builder /src/backtest-runtime/target/release/backtest-runtime /usr/local/bin/backtest-runtime
USER runtime
ENTRYPOINT ["/usr/local/bin/backtest-runtime"]
