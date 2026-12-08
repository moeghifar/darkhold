// Command darkhold is the standalone binary for the Darkhold headless CMS.
//
//	go run main.go db up          apply migrations
//	go run main.go schema sync    register the built-in content types
//	go run main.go serve          start the service
//
// Darkhold is usable two ways: as this binary, or embedded as a library via
// github.com/moeghifar/darkhold/pkg. This file and cmd/ are the only places that
// read the environment, exit the process, or panic — see AGENTS.md,
// "library-first constraints".
package main

import (
	"os"

	"github.com/moeghifar/darkhold/cmd"
	"github.com/moeghifar/darkhold/config"
)

// AppVersion is injected at build time:
//
//	go build -ldflags "-X main.AppVersion=$(git describe --tags --always)" -o darkhold .
//
// It carries no `env` tag in config.Config, so envy skips it.
var AppVersion = "local"

func main() {
	// --version and --help print static text and connect to nothing, so they
	// must work without a database. Every other invocation loads configuration
	// and aborts if a required variable is missing.
	conf := config.Config{}
	if cmd.NeedsConfig(os.Args[1:]) {
		conf = config.Load()
	}
	conf.AppVersion = AppVersion

	cmd.Init(conf)
}
