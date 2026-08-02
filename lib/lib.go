// Package lib is the foundation layer: process-wide setup and helpers that
// depend on nothing else in this module.
//
// It may import third-party libraries; it may not import any darkhold package.
// It takes plain option structs, never config.Config, so it stays trivially
// testable and usable from an embedded host.
package lib

import (
	"fmt"
	"io"
	"log/slog"
	"os"
	"strings"
)

// LogOptions configures the process logger.
type LogOptions struct {
	Level  string // "debug" | "info" | "warn" | "error"
	Format string // "json" | "text"
	Output io.Writer
}

// Init configures the standard library logger for the process.
//
// This mutates global state (slog.SetDefault) and is therefore only ever called
// from the darkhold binary. An embedded host owns its own logger; nothing in
// module/ or infra/ may call this.
func Init(opt LogOptions) error {
	level, err := ParseLevel(opt.Level)
	if err != nil {
		return err
	}

	out := opt.Output
	if out == nil {
		out = os.Stdout
	}

	var h slog.Handler
	switch strings.ToLower(opt.Format) {
	case "text":
		h = slog.NewTextHandler(out, &slog.HandlerOptions{Level: level})
	case "", "json":
		h = slog.NewJSONHandler(out, &slog.HandlerOptions{Level: level})
	default:
		return fmt.Errorf("unknown log format %q", opt.Format)
	}

	slog.SetDefault(slog.New(h))
	return nil
}

// ParseLevel maps a configured level name onto a slog.Level.
func ParseLevel(level string) (slog.Level, error) {
	switch strings.ToLower(level) {
	case "debug":
		return slog.LevelDebug, nil
	case "", "info":
		return slog.LevelInfo, nil
	case "warn", "warning":
		return slog.LevelWarn, nil
	case "error":
		return slog.LevelError, nil
	default:
		return slog.LevelInfo, fmt.Errorf("unknown log level %q", level)
	}
}
