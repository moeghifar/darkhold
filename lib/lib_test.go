package lib_test

import (
	"bytes"
	json "github.com/goccy/go-json"
	"log/slog"
	"strings"
	"testing"

	"github.com/moeghifar/darkhold/lib"
)

func TestParseLevel(t *testing.T) {
	tests := []struct {
		in      string
		want    slog.Level
		wantErr bool
	}{
		{"debug", slog.LevelDebug, false},
		{"DEBUG", slog.LevelDebug, false},
		{"info", slog.LevelInfo, false},
		{"", slog.LevelInfo, false},
		{"warn", slog.LevelWarn, false},
		{"warning", slog.LevelWarn, false},
		{"error", slog.LevelError, false},
		{"ERROR", slog.LevelError, false},
		{"verbose", slog.LevelInfo, true},
	}

	for _, tc := range tests {
		got, err := lib.ParseLevel(tc.in)
		if (err != nil) != tc.wantErr {
			t.Fatalf("ParseLevel(%q) error = %v, wantErr %v", tc.in, err, tc.wantErr)
		}
		if got != tc.want {
			t.Errorf("ParseLevel(%q) = %v, want %v", tc.in, got, tc.want)
		}
	}
}

func TestInitWritesStructuredJSON(t *testing.T) {
	var buf bytes.Buffer

	if err := lib.Init(lib.LogOptions{Level: "debug", Format: "json", Output: &buf}); err != nil {
		t.Fatalf("Init: %v", err)
	}
	slog.Info("hello", "key", "value")

	var line map[string]any
	if err := json.Unmarshal(buf.Bytes(), &line); err != nil {
		t.Fatalf("output is not JSON: %v\n%s", err, buf.String())
	}
	if line["msg"] != "hello" || line["key"] != "value" {
		t.Fatalf("unexpected log line: %v", line)
	}
}

func TestInitRespectsLevel(t *testing.T) {
	var buf bytes.Buffer

	if err := lib.Init(lib.LogOptions{Level: "warn", Format: "text", Output: &buf}); err != nil {
		t.Fatalf("Init: %v", err)
	}

	slog.Info("should be filtered")
	slog.Warn("should appear")

	out := buf.String()
	if strings.Contains(out, "should be filtered") {
		t.Errorf("info line survived a warn threshold:\n%s", out)
	}
	if !strings.Contains(out, "should appear") {
		t.Errorf("warn line was dropped:\n%s", out)
	}
}

func TestInitRejectsUnknownOptions(t *testing.T) {
	if err := lib.Init(lib.LogOptions{Level: "chatty"}); err == nil {
		t.Error("expected an unknown level to be rejected")
	}
	if err := lib.Init(lib.LogOptions{Format: "xml"}); err == nil {
		t.Error("expected an unknown format to be rejected")
	}
}
