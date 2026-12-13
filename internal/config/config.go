package config

import (
	"errors"
	"fmt"
	"net"
	"os"
	"strconv"
	"strings"
	"time"
)

const (
	defaultServerPort     = 8080
	defaultMaxHeaderBytes = 64 << 10
)

var defaultBrowserOrigins = []string{
	"http://localhost:3000",
	"http://127.0.0.1:3000",
}

type Config struct {
	Log       LogConfig
	Server    ServerConfig
	Redis     RedisConfig
	HTTP      HTTPConfig
	WebSocket WebSocketConfig
}

type LogConfig struct {
	Environment string
	Format      string
	Level       string
}

type ServerConfig struct {
	Address           string
	ReadHeaderTimeout time.Duration
	ReadTimeout       time.Duration
	WriteTimeout      time.Duration
	IdleTimeout       time.Duration
	ShutdownTimeout   time.Duration
	MaxHeaderBytes    int
}

type RedisConfig struct {
	Address        string
	Password       string
	Database       int
	KeyPrefix      string
	ConnectTimeout time.Duration
	DialTimeout    time.Duration
	ReadTimeout    time.Duration
	WriteTimeout   time.Duration
}

type HTTPConfig struct {
	AllowedOrigins     []string
	HealthCheckTimeout time.Duration
}

type WebSocketConfig struct {
	AllowedOrigins []string
}

func Load() (Config, error) {
	environment := envOrDefault("APP_ENV", "development")

	var loadErrors []error

	address, err := serverAddress()
	if err != nil {
		loadErrors = append(loadErrors, err)
	}

	readHeaderTimeout, err := durationEnv(
		"SERVER_READ_HEADER_TIMEOUT",
		5*time.Second,
	)
	if err != nil {
		loadErrors = append(loadErrors, err)
	}

	readTimeout, err := durationEnv("SERVER_READ_TIMEOUT", 15*time.Second)
	if err != nil {
		loadErrors = append(loadErrors, err)
	}

	writeTimeout, err := durationEnv(
		"SERVER_WRITE_TIMEOUT",
		15*time.Second,
	)
	if err != nil {
		loadErrors = append(loadErrors, err)
	}

	idleTimeout, err := durationEnv("SERVER_IDLE_TIMEOUT", 60*time.Second)
	if err != nil {
		loadErrors = append(loadErrors, err)
	}

	shutdownTimeout, err := durationEnv(
		"SERVER_SHUTDOWN_TIMEOUT",
		10*time.Second,
	)
	if err != nil {
		loadErrors = append(loadErrors, err)
	}

	maxHeaderBytes, err := positiveIntEnv(
		"SERVER_MAX_HEADER_BYTES",
		defaultMaxHeaderBytes,
	)
	if err != nil {
		loadErrors = append(loadErrors, err)
	}

	redisDatabase, err := nonNegativeIntEnv("REDIS_DB", 0)
	if err != nil {
		loadErrors = append(loadErrors, err)
	}

	redisConnectTimeout, err := durationEnv(
		"REDIS_CONNECT_TIMEOUT",
		10*time.Second,
	)
	if err != nil {
		loadErrors = append(loadErrors, err)
	}

	redisDialTimeout, err := durationEnv(
		"REDIS_DIAL_TIMEOUT",
		5*time.Second,
	)
	if err != nil {
		loadErrors = append(loadErrors, err)
	}

	redisReadTimeout, err := durationEnv(
		"REDIS_READ_TIMEOUT",
		3*time.Second,
	)
	if err != nil {
		loadErrors = append(loadErrors, err)
	}

	redisWriteTimeout, err := durationEnv(
		"REDIS_WRITE_TIMEOUT",
		3*time.Second,
	)
	if err != nil {
		loadErrors = append(loadErrors, err)
	}

	healthCheckTimeout, err := durationEnv(
		"HEALTH_CHECK_TIMEOUT",
		time.Second,
	)
	if err != nil {
		loadErrors = append(loadErrors, err)
	}

	if len(loadErrors) > 0 {
		return Config{}, fmt.Errorf(
			"load configuration: %w",
			errors.Join(loadErrors...),
		)
	}

	return Config{
		Log: LogConfig{
			Environment: environment,
			Format:      strings.TrimSpace(os.Getenv("LOG_FORMAT")),
			Level:       envOrDefault("LOG_LEVEL", "info"),
		},
		Server: ServerConfig{
			Address:           address,
			ReadHeaderTimeout: readHeaderTimeout,
			ReadTimeout:       readTimeout,
			WriteTimeout:      writeTimeout,
			IdleTimeout:       idleTimeout,
			ShutdownTimeout:   shutdownTimeout,
			MaxHeaderBytes:    maxHeaderBytes,
		},
		Redis: RedisConfig{
			Address:        envOrDefault("REDIS_ADDR", "localhost:6379"),
			Password:       os.Getenv("REDIS_PASSWORD"),
			Database:       redisDatabase,
			KeyPrefix:      strings.TrimSpace(os.Getenv("REDIS_KEY_PREFIX")),
			ConnectTimeout: redisConnectTimeout,
			DialTimeout:    redisDialTimeout,
			ReadTimeout:    redisReadTimeout,
			WriteTimeout:   redisWriteTimeout,
		},
		HTTP: HTTPConfig{
			AllowedOrigins:     csvEnv("HTTP_ALLOWED_ORIGINS", defaultBrowserOrigins),
			HealthCheckTimeout: healthCheckTimeout,
		},
		WebSocket: WebSocketConfig{
			AllowedOrigins: csvEnv("WS_ALLOWED_ORIGINS", defaultBrowserOrigins),
		},
	}, nil
}

func serverAddress() (string, error) {
	address := strings.TrimSpace(os.Getenv("SERVER_ADDR"))
	if address == "" {
		portKey := "SERVER_PORT"
		portValue := strings.TrimSpace(os.Getenv("SERVER_PORT"))
		if portValue == "" {
			portKey = "PORT"
			portValue = strings.TrimSpace(os.Getenv("PORT"))
		}
		if portValue == "" {
			portKey = "SERVER_PORT"
			portValue = strconv.Itoa(defaultServerPort)
		}

		port, err := parsePort(portKey, portValue)
		if err != nil {
			return "", err
		}
		return ":" + strconv.Itoa(port), nil
	}

	_, portValue, err := net.SplitHostPort(address)
	if err != nil {
		return "", fmt.Errorf("SERVER_ADDR %q: %w", address, err)
	}
	if _, err := parsePort("SERVER_ADDR", portValue); err != nil {
		return "", err
	}
	return address, nil
}

func parsePort(key, value string) (int, error) {
	port, err := strconv.Atoi(value)
	if err != nil || port < 1 || port > 65535 {
		return 0, fmt.Errorf("%s must contain a port from 1 to 65535", key)
	}
	return port, nil
}

func durationEnv(key string, fallback time.Duration) (time.Duration, error) {
	value := strings.TrimSpace(os.Getenv(key))
	if value == "" {
		return fallback, nil
	}

	duration, err := time.ParseDuration(value)
	if err != nil {
		return 0, fmt.Errorf("%s %q: %w", key, value, err)
	}
	if duration <= 0 {
		return 0, fmt.Errorf("%s must be greater than zero", key)
	}
	return duration, nil
}

func positiveIntEnv(key string, fallback int) (int, error) {
	value, err := intEnv(key, fallback)
	if err != nil {
		return 0, err
	}
	if value <= 0 {
		return 0, fmt.Errorf("%s must be greater than zero", key)
	}
	return value, nil
}

func nonNegativeIntEnv(key string, fallback int) (int, error) {
	value, err := intEnv(key, fallback)
	if err != nil {
		return 0, err
	}
	if value < 0 {
		return 0, fmt.Errorf("%s must not be negative", key)
	}
	return value, nil
}

func intEnv(key string, fallback int) (int, error) {
	value := strings.TrimSpace(os.Getenv(key))
	if value == "" {
		return fallback, nil
	}

	parsed, err := strconv.Atoi(value)
	if err != nil {
		return 0, fmt.Errorf("%s %q: %w", key, value, err)
	}
	return parsed, nil
}

func csvEnv(key string, fallback []string) []string {
	value := strings.TrimSpace(os.Getenv(key))
	if value == "" {
		return append([]string(nil), fallback...)
	}

	parts := strings.Split(value, ",")
	values := make([]string, 0, len(parts))
	for _, part := range parts {
		if part = strings.TrimSpace(part); part != "" {
			values = append(values, part)
		}
	}
	return values
}

func envOrDefault(key, fallback string) string {
	value := strings.TrimSpace(os.Getenv(key))
	if value == "" {
		return fallback
	}
	return value
}
