package config_test

import (
	"strings"
	"testing"

	"github.com/moeghifar/darkhold/config"
)

func TestLoadAppliesDefaults(t *testing.T) {
	t.Setenv("DB_DSN", "postgres://user:pass@localhost:5432/db?sslmode=disable")

	conf := config.Load()

	if conf.App.Name != "darkhold" {
		t.Errorf("App.Name = %q, want %q", conf.App.Name, "darkhold")
	}
	if conf.App.Env != "local" {
		t.Errorf("App.Env = %q, want %q", conf.App.Env, "local")
	}
	if conf.App.Port != 8080 {
		t.Errorf("App.Port = %d, want 8080", conf.App.Port)
	}
	if conf.Database.MaxPoolSize != 10 {
		t.Errorf("Database.MaxPoolSize = %d, want 10", conf.Database.MaxPoolSize)
	}
	if conf.Log.Level != "info" || conf.Log.Format != "json" {
		t.Errorf("Log = %+v, want level=info format=json", conf.Log)
	}

	// AppVersion carries no env tag — it comes from the linker, and envy must
	// leave it alone.
	if conf.AppVersion != "" {
		t.Errorf("AppVersion = %q, want empty until main injects it", conf.AppVersion)
	}
}

func TestLoadReadsTheEnvironment(t *testing.T) {
	t.Setenv("DB_DSN", "postgres://example")
	t.Setenv("APP_NAME", "custom")
	t.Setenv("APP_PORT", "9999")
	t.Setenv("LOG_LEVEL", "debug")
	t.Setenv("DB_MAX_POOL", "42")

	conf := config.Load()

	if conf.Database.DSN != "postgres://example" {
		t.Errorf("DSN = %q", conf.Database.DSN)
	}
	if conf.App.Name != "custom" {
		t.Errorf("App.Name = %q, want %q", conf.App.Name, "custom")
	}
	if conf.App.Port != 9999 {
		t.Errorf("App.Port = %d, want 9999", conf.App.Port)
	}
	if conf.Log.Level != "debug" {
		t.Errorf("Log.Level = %q, want debug", conf.Log.Level)
	}
	if conf.Database.MaxPoolSize != 42 {
		t.Errorf("MaxPoolSize = %d, want 42", conf.Database.MaxPoolSize)
	}
}

// A missing DB_DSN must abort startup. A service that boots on half a
// configuration fails later, further from the cause, and in production.
func TestLoadPanicsWithoutRequiredVars(t *testing.T) {
	t.Setenv("DB_DSN", "")

	defer func() {
		r := recover()
		if r == nil {
			t.Fatal("expected Load to panic when DB_DSN is missing")
		}
		if msg, ok := r.(string); !ok || !strings.Contains(msg, "DB_DSN") {
			t.Fatalf("panic did not name the missing variable: %v", r)
		}
	}()

	config.Load()
}
