package cmd

import (
	"context"
	"errors"
	"fmt"

	"github.com/moeghifar/libgo/pkg/climd"

	"github.com/moeghifar/darkhold/config"
	"github.com/moeghifar/darkhold/migrations"
)

var errHTTPPresenterNotImplemented = errors.New(
	"the HTTP presenter is not implemented yet (consumption mode 1); run without --http")

// migrationCommand exposes schema migrations.
//
// Migrations are an infrastructure concern and run as an explicit command,
// never on application boot: a process that migrates on startup migrates once
// per replica, concurrently, during a rolling deploy.
func migrationCommand(conf config.Config) climd.Command {
	return climd.Command{
		Name:  "db",
		Short: "Database migration operations",
		SubCommands: []climd.SubCommand{
			{
				Name:  "up",
				Short: "Apply all pending migrations",
				Run: func(ctx context.Context, _ []string, _ map[string]string) error {
					deps, err := boot(ctx, conf)
					if err != nil {
						return err
					}
					defer deps.Close()

					if err := migrations.Up(ctx, deps.DB); err != nil {
						return err
					}
					fmt.Println("migrations applied")
					return nil
				},
			},
			{
				Name:  "rollback",
				Short: "Revert the last applied migration group",
				Run: func(ctx context.Context, _ []string, _ map[string]string) error {
					deps, err := boot(ctx, conf)
					if err != nil {
						return err
					}
					defer deps.Close()

					if err := migrations.Rollback(ctx, deps.DB); err != nil {
						return err
					}
					fmt.Println("rollback complete")
					return nil
				},
			},
			{
				Name:  "status",
				Short: "Show which migrations have been applied",
				Run: func(ctx context.Context, _ []string, _ map[string]string) error {
					deps, err := boot(ctx, conf)
					if err != nil {
						return err
					}
					defer deps.Close()

					ms, err := migrations.Status(ctx, deps.DB)
					if err != nil {
						return err
					}
					for _, m := range ms {
						state := "pending"
						if !m.MigratedAt.IsZero() {
							state = m.MigratedAt.Format("2006-01-02 15:04:05")
						}
						fmt.Printf("%-40s %s\n", m.Name+"_"+m.Comment, state)
					}
					return nil
				},
			},
			{
				Name:  "create",
				Short: "Scaffold a new migration file",
				Flags: []climd.Flag{
					{Name: "name", Short: "n", Usage: "migration name", Required: true},
				},
				Run: func(ctx context.Context, _ []string, flags map[string]string) error {
					name := flags["name"]
					if name == "" {
						name = flags["n"]
					}

					paths, err := migrations.Create(ctx, "migrations/sql", name)
					if err != nil {
						return err
					}
					for _, p := range paths {
						fmt.Println("created", p)
					}
					return nil
				},
			},
		},
	}
}
