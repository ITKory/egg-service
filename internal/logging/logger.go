package logging

import (
	"fmt"
	"strings"

	"chaos-egg/internal/config"

	"go.uber.org/zap"
	"go.uber.org/zap/zapcore"
)

func New(logConfig config.LogConfig) (*zap.Logger, error) {
	level, err := parseLevel(logConfig.Level)
	if err != nil {
		return nil, err
	}

	production := strings.EqualFold(logConfig.Environment, "production") ||
		strings.EqualFold(logConfig.Environment, "prod")
	zapConfig := zap.NewDevelopmentConfig()
	if production || strings.EqualFold(logConfig.Format, "json") {
		zapConfig = zap.NewProductionConfig()
	}

	format, err := normalizeFormat(logConfig.Format, production)
	if err != nil {
		return nil, err
	}

	zapConfig.Level = zap.NewAtomicLevelAt(level)
	zapConfig.Encoding = format
	zapConfig.EncoderConfig.TimeKey = "ts"
	zapConfig.EncoderConfig.EncodeTime = zapcore.ISO8601TimeEncoder

	return zapConfig.Build(zap.AddStacktrace(zapcore.ErrorLevel))
}

type GameLogger struct {
	logger *zap.Logger
}

func ForGame(logger *zap.Logger) GameLogger {
	if logger == nil {
		logger = zap.NewNop()
	}
	return GameLogger{
		logger: logger.WithOptions(zap.AddCallerSkip(1)),
	}
}

func (l GameLogger) Info(message string) {
	l.logger.Info(message)
}

func (l GameLogger) Error(message string, err error) {
	l.logger.Error(message, zap.Error(err))
}

func normalizeFormat(format string, production bool) (string, error) {
	switch normalized := strings.ToLower(strings.TrimSpace(format)); normalized {
	case "":
		if production {
			return "json", nil
		}
		return "console", nil
	case "json", "console":
		return normalized, nil
	default:
		return "", fmt.Errorf(
			"unsupported log format %q (use json or console)",
			format,
		)
	}
}

func parseLevel(value string) (zapcore.Level, error) {
	var level zapcore.Level
	if err := level.UnmarshalText([]byte(strings.ToLower(strings.TrimSpace(value)))); err != nil {
		return level, fmt.Errorf("parse log level %q: %w", value, err)
	}
	return level, nil
}
