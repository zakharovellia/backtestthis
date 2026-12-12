# Сервис streamer (Go): потоки котировок провайдеров и горячие минуты в Redis.
# Контекст сборки — корень репозитория (как у backend), поэтому копируется
# только модуль streamer. Статическая сборка без CGo; tzdata нужна календарю бирж.
FROM golang:1.27-alpine AS builder
WORKDIR /src
COPY streamer/ /src/
RUN CGO_ENABLED=0 go build -trimpath -ldflags "-s -w" -o /out/service ./cmd/streamer

FROM alpine:3.21
RUN apk add --no-cache ca-certificates tzdata
COPY --from=builder /out/service /usr/local/bin/service
EXPOSE 8090
ENTRYPOINT ["/usr/local/bin/service"]
