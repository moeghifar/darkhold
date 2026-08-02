package cmd

import (
	"context"
	"log/slog"
	"os/signal"
	"syscall"

	"github.com/moeghifar/libgo/pkg/climd"

	"github.com/moeghifar/darkhold/config"
	"github.com/moeghifar/darkhold/infra"
	"github.com/moeghifar/darkhold/lib"
)

// serveCommand boots the service.
//
// Construction runs bottom-up — lib, infra, repository, service, usecase,
// presenter — which is the mirror image of the request path. A presenter cannot
// exist until its usecase does.
func serveCommand(conf config.Config) climd.Command {
	return climd.Command{
		Name:  "serve",
		Short: "Start the service",
		Long:  "Boots infra and modules, then serves the selected presenters.",
		Flags: []climd.Flag{
			{Name: "http", Usage: "enable the HTTP presenter"},
		},
		Run: func(ctx context.Context, _ []string, flags map[string]string) error {
			ctx, stop := signal.NotifyContext(ctx, syscall.SIGINT, syscall.SIGTERM)
			defer stop()

			deps, err := boot(ctx, conf)
			if err != nil {
				return err
			}
			defer func() {
				if err := deps.Close(); err != nil {
					slog.Error("closing dependencies", "error", err)
				}
			}()

			if _, ok := flags["http"]; ok {
				// The HTTP presenter is consumption mode 1 and is not built yet.
				// Failing loudly beats booting a server that serves nothing.
				return errHTTPPresenterNotImplemented
			}

			slog.Info("darkhold started",
				"version", conf.AppVersion,
				"env", conf.App.Env,
				"presenters", "none")

			<-ctx.Done()
			slog.Info("shutdown signal received, stopping")
			return nil
		},
	}
}

// boot runs the foundation layers common to every command that touches the
// database.
func boot(ctx context.Context, conf config.Config) (*infra.Dependencies, error) {
	if err := lib.Init(lib.LogOptions{Level: conf.Log.Level, Format: conf.Log.Format}); err != nil {
		return nil, err
	}

	return infra.Init(ctx, infra.Options{
		DSN:         conf.Database.DSN,
		MaxPoolSize: conf.Database.MaxPoolSize,
	})
}
