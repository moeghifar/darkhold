package cmd

import (
	"context"
	"fmt"

	"github.com/moeghifar/libgo/pkg/climd"

	"github.com/moeghifar/darkhold/config"
	darkhold "github.com/moeghifar/darkhold/pkg"
)

// schemaCommand registers and inspects content types.
//
// Content types are rows, not DDL: they are written through the same service
// the API uses, not seeded by a migration. A migration would freeze a type at
// the day it was written and let the file and the database diverge silently
// from then on.
func schemaCommand(conf config.Config) climd.Command {
	return climd.Command{
		Name:  "schema",
		Short: "Content type registry operations",
		SubCommands: []climd.SubCommand{
			{
				Name:  "sync",
				Short: "Register the built-in content types (idempotent)",
				Run: func(ctx context.Context, _ []string, _ map[string]string) error {
					deps, err := boot(ctx, conf)
					if err != nil {
						return err
					}
					defer deps.Close()

					dh, err := darkhold.New(deps.DB, darkhold.Options{})
					if err != nil {
						return err
					}

					results, err := dh.SyncSchemas(ctx)
					// Print what did land before returning the failure: on a
					// partial sync, which types made it is the first thing
					// anyone needs to know.
					for _, r := range results {
						fmt.Printf("%-20s v%-4d %s\n", r.Key, r.Version, r.Outcome)
					}
					return err
				},
			},
			{
				Name:  "list",
				Short: "List registered content types",
				Run: func(ctx context.Context, _ []string, _ map[string]string) error {
					deps, err := boot(ctx, conf)
					if err != nil {
						return err
					}
					defer deps.Close()

					dh, err := darkhold.New(deps.DB, darkhold.Options{})
					if err != nil {
						return err
					}

					schemas, err := dh.Schemas.List(ctx)
					if err != nil {
						return err
					}
					for _, s := range schemas {
						fmt.Printf("%-20s v%-4d %s\n", s.Key, s.Version, s.Name)
					}
					return nil
				},
			},
		},
	}
}
