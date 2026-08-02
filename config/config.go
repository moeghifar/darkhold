// Package config holds the typed configuration for the darkhold binary.
//
// It is consumed by cmd/ and main.go only. Nothing under module/, infra/, or
// lib/ may import it: an embedded host configures Darkhold through plain option
// structs, and must never be forced to set environment variables to satisfy an
// imported package.
package config

import "github.com/moeghifar/libgo/pkg/envy"

// Config is the full configuration of the standalone binary.
type Config struct {
	// AppVersion is injected by the linker, not the environment, so it carries
	// no `env` tag and envy skips it.
	AppVersion string

	App struct {
		Name string `env:"APP_NAME" default:"darkhold"`
		Env  string `env:"APP_ENV"  default:"local"`
		Port int    `env:"APP_PORT" default:"8080"`
	}

	Database struct {
		DSN         string `env:"DB_DSN" required:"true"`
		MaxPoolSize int    `env:"DB_MAX_POOL" default:"10"`
	}

	Log struct {
		Level  string `env:"LOG_LEVEL"  default:"info"`
		Format string `env:"LOG_FORMAT" default:"json"`
	}
}

// Load reads the configuration from the environment.
//
// It panics when a required variable is missing. That is deliberate and is the
// one sanctioned panic in the codebase: a service running on half a
// configuration fails later, further from the cause, and in production.
func Load() Config {
	var c Config
	if err := envy.Load(&c); err != nil {
		panic("config: " + err.Error())
	}
	return c
}
