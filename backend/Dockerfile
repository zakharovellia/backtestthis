# Контекст сборки — корень репозитория (как у dashboard и streamer).
FROM golang:1.27-alpine AS builder
WORKDIR /src
ARG APP_VERSION=dev
ARG APP_COMMIT=
ARG APP_BUILT_AT=
COPY backend/go.mod backend/go.sum ./
RUN go mod download
COPY backend/ .
RUN CGO_ENABLED=0 go build -trimpath \
    -ldflags "-s -w -X github.com/zakharovellia/backtestthis/backend/internal/buildinfo.Version=${APP_VERSION} -X github.com/zakharovellia/backtestthis/backend/internal/buildinfo.Commit=${APP_COMMIT} -X github.com/zakharovellia/backtestthis/backend/internal/buildinfo.BuiltAt=${APP_BUILT_AT}" \
    -o /out/backend ./cmd/backend

FROM alpine:3.21
RUN apk add --no-cache ca-certificates tzdata
COPY --from=builder /out/backend /usr/local/bin/backend
EXPOSE 8080
ENTRYPOINT ["/usr/local/bin/backend"]
