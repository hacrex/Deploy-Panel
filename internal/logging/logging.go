// Package logging builds the process logger from DP_LOG_LEVEL.
package logging

import (
	"log/slog"
	"os"
)

// New returns a text logger at the given level. Unknown levels fall back to
// info; config.Validate rejects unknown levels before this is called.
func New(level string) *slog.Logger {
	var l slog.Level
	switch level {
	case "debug":
		l = slog.LevelDebug
	case "warn":
		l = slog.LevelWarn
	case "error":
		l = slog.LevelError
	default:
		l = slog.LevelInfo
	}
	return slog.New(slog.NewTextHandler(os.Stderr, &slog.HandlerOptions{Level: l}))
}
