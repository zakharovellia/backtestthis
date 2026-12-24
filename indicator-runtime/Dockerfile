# Pure stateless gRPC indicator runtime (built-in Rust via `kand` + sandboxed Luau).
# Build context: repository root (needs both `proto/` and `indicator-runtime/`).
FROM rust:1.100-bookworm AS builder
WORKDIR /src
RUN apt-get update \
    && apt-get install -y --no-install-recommends g++ cmake pkg-config ca-certificates \
    && rm -rf /var/lib/apt/lists/*
COPY proto/ ./proto/
COPY indicator-runtime/ ./indicator-runtime/
WORKDIR /src/indicator-runtime
ARG APP_VERSION=dev
ARG APP_COMMIT=
ARG APP_BUILT_AT=
ENV APP_VERSION=$APP_VERSION APP_COMMIT=$APP_COMMIT APP_BUILT_AT=$APP_BUILT_AT
RUN cargo build --release --bin indicator-runtime

FROM debian:bookworm-slim
RUN apt-get update \
    && apt-get install -y --no-install-recommends ca-certificates tzdata libstdc++6 \
    && rm -rf /var/lib/apt/lists/* \
    && useradd -r -u 10001 -m runtime
COPY --from=builder /src/indicator-runtime/target/release/indicator-runtime /usr/local/bin/indicator-runtime
USER runtime
EXPOSE 50051
ENTRYPOINT ["/usr/local/bin/indicator-runtime"]
