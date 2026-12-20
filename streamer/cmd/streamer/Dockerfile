# Сервис streamer (Go): потоки котировок провайдеров и горячие минуты в Redis.
# Контекст сборки — корень репозитория (как у backend), поэтому копируется
# только модуль streamer. Статическая сборка без CGo; tzdata нужна календарю бирж.
FROM golang:1.27-alpine AS builder
WORKDIR /src
# Сначала модули: слой кэша живёт, пока не изменились go.mod и go.sum.
COPY streamer/go.mod streamer/go.sum ./
RUN go mod download
COPY streamer/ ./
RUN CGO_ENABLED=0 go build -trimpath -ldflags "-s -w" -o /out/streamer ./cmd/streamer

FROM alpine:3.21
# Сертификаты — HTTPS и WSS к биржам; tzdata — календарю бирж с часовым поясом.
# Непривилегированный пользователь без домашнего каталога: контейнеру запись
# в файловую систему не нужна, поэтому он не может испортить образ.
RUN apk add --no-cache ca-certificates tzdata && adduser -D -H -u 10001 streamer
USER streamer
COPY --from=builder /out/streamer /usr/local/bin/streamer
EXPOSE 8090
ENTRYPOINT ["/usr/local/bin/streamer"]
