# Образ Rust runtime: один бинарник для ролей runtime-api и runtime-worker.
# Контекст сборки — корень репозитория.
FROM rust:1.100-bookworm AS builder
WORKDIR /src
RUN apt-get update \
    && apt-get install -y --no-install-recommends g++ cmake pkg-config ca-certificates \
    && rm -rf /var/lib/apt/lists/*
COPY runtime/ ./runtime/
WORKDIR /src/runtime
RUN cargo build --release --bin runtime

FROM debian:bookworm-slim
RUN apt-get update \
    && apt-get install -y --no-install-recommends ca-certificates tzdata libstdc++6 curl \
    && rm -rf /var/lib/apt/lists/* \
    && useradd -r -u 10001 -m runtime
COPY --from=builder /src/runtime/target/release/runtime /usr/local/bin/runtime
USER runtime
EXPOSE 8095
ENTRYPOINT ["/usr/local/bin/runtime"]
