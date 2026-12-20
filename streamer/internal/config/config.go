// Package config читает настройки streamer из переменных окружения.
package config

import (
	"errors"
	"fmt"
	"log/slog"
	"net"
	"net/url"
	"os"
	"strconv"
	"strings"
	"time"
)

// Config — настройки сервиса.
type Config struct {
	DB          DB
	Redis       Redis
	SecretsKey  string
	ListenAddr  string
	LogLevel    slog.Level
	Poll        time.Duration
	WatchTTL    time.Duration
	GapLookback time.Duration
}

// DB — параметры PostgreSQL.
type DB struct {
	Host     string
	Port     uint16
	User     string
	Password string
	Database string
	Schema   string
}

// DSN — строка подключения к PostgreSQL.
func (db DB) DSN() string {
	connection := &url.URL{
		Scheme: "postgres",
		User:   url.UserPassword(db.User, db.Password),
		Host:   net.JoinHostPort(db.Host, strconv.Itoa(int(db.Port))),
		Path:   "/" + db.Database,
	}
	return connection.String()
}

// Redis — параметры Redis.
type Redis struct {
	Host     string
	Port     uint16
	Password string
	DB       int
}

// Addr — адрес host:port для клиента Redis.
func (r Redis) Addr() string {
	return net.JoinHostPort(r.Host, strconv.Itoa(int(r.Port)))
}

// FromEnv собирает настройки из окружения.
func FromEnv() (*Config, error) {
	dbPort, err := port("DB_PORT", 5432)
	if err != nil {
		return nil, err
	}
	schema, err := schemaIdent("DB_SCHEMA", "backtestthis")
	if err != nil {
		return nil, err
	}
	redisPort, err := port("REDIS_PORT", 6379)
	if err != nil {
		return nil, err
	}
	redisDB, err := integer("REDIS_DB", 0)
	if err != nil {
		return nil, err
	}
	if redisDB < 0 {
		return nil, fmt.Errorf("REDIS_DB: неверный номер базы %d", redisDB)
	}
	secretsKey := strings.TrimSpace(os.Getenv("PROVIDER_SECRETS_KEY"))
	if secretsKey == "" {
		return nil, errors.New("PROVIDER_SECRETS_KEY не задан")
	}
	listenAddr, err := addr("STREAMER_LISTEN_ADDR", "0.0.0.0:8090")
	if err != nil {
		return nil, err
	}
	level, err := logLevel("LOG_LEVEL", "info")
	if err != nil {
		return nil, err
	}
	poll, err := seconds("STREAMER_POLL_SECONDS", 2)
	if err != nil {
		return nil, err
	}
	watchTTL, err := seconds("STREAMER_WATCH_TTL_SECONDS", 90)
	if err != nil {
		return nil, err
	}
	gapLookback, err := seconds("STREAMER_GAP_LOOKBACK_SECONDS", 24*60*60)
	if err != nil {
		return nil, err
	}
	return &Config{
		DB: DB{
			Host:     trimmed("DB_HOST", "localhost"),
			Port:     dbPort,
			User:     str("DB_USER", "worker"),
			Password: str("DB_PASSWORD", ""),
			Database: str("DB_DATABASE", "mydatabase"),
			Schema:   schema,
		},
		Redis: Redis{
			Host:     trimmed("REDIS_HOST", "localhost"),
			Port:     redisPort,
			Password: str("REDIS_PASSWORD", ""),
			DB:       int(redisDB),
		},
		SecretsKey:  secretsKey,
		ListenAddr:  listenAddr,
		LogLevel:    level,
		Poll:        poll,
		WatchTTL:    watchTTL,
		GapLookback: gapLookback,
	}, nil
}

func str(name, def string) string {
	if value, ok := os.LookupEnv(name); ok {
		return value
	}
	return def
}

func trimmed(name, def string) string {
	return strings.TrimSpace(str(name, def))
}

func integer(name string, def int64) (int64, error) {
	raw, ok := os.LookupEnv(name)
	if !ok {
		return def, nil
	}
	value, err := strconv.ParseInt(strings.TrimSpace(raw), 10, 64)
	if err != nil {
		return 0, fmt.Errorf("%s: неверное значение %q", name, raw)
	}
	return value, nil
}

func seconds(name string, def int64) (time.Duration, error) {
	value, err := integer(name, def)
	if err != nil {
		return 0, err
	}
	if value <= 0 {
		return 0, fmt.Errorf("%s: должно быть больше нуля", name)
	}
	return time.Duration(value) * time.Second, nil
}

func port(name string, def uint16) (uint16, error) {
	value, err := integer(name, int64(def))
	if err != nil {
		return 0, err
	}
	if value <= 0 || value > 65535 {
		return 0, fmt.Errorf("%s: неверный порт %d", name, value)
	}
	return uint16(value), nil
}

func addr(name, def string) (string, error) {
	value := strings.TrimSpace(str(name, def))
	if _, _, err := net.SplitHostPort(value); err != nil {
		return "", fmt.Errorf("%s: неверный адрес %q", name, value)
	}
	return value, nil
}

func schemaIdent(name, def string) (string, error) {
	value := trimmed(name, def)
	if value == "" {
		return "", fmt.Errorf("%s: пустой идентификатор", name)
	}
	for i, c := range value {
		isLetter := c >= 'a' && c <= 'z' || c >= 'A' && c <= 'Z'
		isDigit := c >= '0' && c <= '9'
		if isLetter || c == '_' || (i > 0 && isDigit) {
			continue
		}
		return "", fmt.Errorf("%s: недопустимый идентификатор %q", name, value)
	}
	return value, nil
}

func logLevel(name, def string) (slog.Level, error) {
	raw := trimmed(name, def)
	switch strings.ToLower(raw) {
	case "debug":
		return slog.LevelDebug, nil
	case "info":
		return slog.LevelInfo, nil
	case "warn":
		return slog.LevelWarn, nil
	case "error":
		return slog.LevelError, nil
	default:
		return 0, fmt.Errorf("%s: неизвестный уровень %q", name, raw)
	}
}
