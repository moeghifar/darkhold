// Package cmd assembles the command-line interface of the darkhold binary.
//
// This package and main.go are the only places allowed to exit the process or
// read configuration from the environment. Everything below returns errors and
// lets the caller decide.
package cmd

import (
	"fmt"
	"os"

	"github.com/moeghifar/libgo/pkg/climd"

	"github.com/moeghifar/darkhold/config"
)

// defaultCommand runs when the binary is invoked with no arguments. The
// standalone binary is a server first: `go run main.go` starts it.
const defaultCommand = "serve"

// Init builds the CLI and hands control to climd, which dispatches on os.Args
// and exits non-zero on failure.
func Init(conf config.Config) {
	app := climd.AppConfig{
		Name:        conf.App.Name,
		Version:     conf.AppVersion,
		Description: "Darkhold — schema-driven headless CMS",
		Commands: []climd.Command{
			serveCommand(conf),
			migrationCommand(conf),
			schemaCommand(conf),
		},
	}

	args := os.Args[1:]
	if len(args) == 0 {
		args = []string{defaultCommand}
	}

	// climd.Execute reads os.Args itself, so the default is applied by calling
	// Run directly.
	if err := climd.Run(app, args); err != nil {
		fmt.Fprintf(os.Stderr, "Error: %v\n", err)
		os.Exit(1)
	}
}
