# Контейнер maintenance: исполняет фоновые задания расписаний (загрузка
# котировок Finam, Bybit, Hyperliquid). Контекст сборки — корень репозитория,
# как у backend и streamer. Статическая сборка без CGo; tzdata нужна cron-
# расписаниям с часовым поясом.
FROM golang:1.27-alpine AS builder
WORKDIR /src
COPY backend/go.mod backend/go.sum ./backend/
COPY maintenance/go.mod maintenance/go.sum ./maintenance/
RUN cd maintenance && go mod download
COPY backend/ ./backend/
COPY maintenance/ ./maintenance/
RUN cd maintenance && CGO_ENABLED=0 go build -trimpath -ldflags "-s -w" -o /out/maintenance ./cmd/maintenance

FROM alpine:3.21
# Сертификаты — HTTPS к биржам; tzdata — cron-расписаниям с часовым поясом.
# Непривилегированный пользователь без домашнего каталога: контейнеру запись
# в файловую систему не нужна.
RUN apk add --no-cache ca-certificates tzdata && adduser -D -H -u 10001 maintenance
USER maintenance
COPY --from=builder /out/maintenance /usr/local/bin/maintenance
ENTRYPOINT ["/usr/local/bin/maintenance"]
