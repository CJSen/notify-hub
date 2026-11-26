package logx

import (
	"io"
	"log/slog"
	"os"
	"strings"
)

// Level 供热加载调整日志级别（BR-15-06）。
var Level = new(slog.LevelVar)

func New(_ string) *slog.Logger {
	Level.Set(slog.LevelInfo)
	h := slog.NewJSONHandler(os.Stdout, &slog.HandlerOptions{Level: Level})
	return slog.New(h)
}

func SetLevel(s string) {
	switch strings.ToLower(strings.TrimSpace(s)) {
	case "debug":
		Level.Set(slog.LevelDebug)
	case "warn", "warning":
		Level.Set(slog.LevelWarn)
	case "error":
		Level.Set(slog.LevelError)
	default:
		Level.Set(slog.LevelInfo)
	}
}

// NewText 用于 CLI 输出，避免刷 JSON 噪音。
func NewText(w io.Writer) *slog.Logger {
	return slog.New(slog.NewTextHandler(w, &slog.HandlerOptions{Level: slog.LevelWarn}))
}
