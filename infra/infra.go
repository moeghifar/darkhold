// Package infra owns connections to external systems.
//
// Only repository packages may import it. No service, usecase, or presenter
// ever touches a raw database handle.
//
// An embedded host does not use this package at all: it opens its own *bun.DB
// and hands it to darkhold.New. Init exists for the standalone binary.
package infra

import (
	"context"
	"database/sql"
	"fmt"
	"time"

	"github.com/uptrace/bun"
	"github.com/uptrace/bun/dialect/pgdialect"
	"github.com/uptrace/bun/driver/pgdriver"
)

// Options configures the connections Init opens. Plain values only — infra does
// not import config.
type Options struct {
	DSN         string
	MaxPoolSize int
	// PingTimeout bounds the connectivity check Init performs. Zero means 5s.
	PingTimeout time.Duration
}

// Dependencies holds every external client the application layers consume.
type Dependencies struct {
	DB *bun.DB
}

// Close releases every connection held. Safe on a nil receiver.
func (d *Dependencies) Close() error {
	if d == nil || d.DB == nil {
		return nil
	}
	return d.DB.Close()
}

// Init opens and verifies the connections described by opt.
//
// It returns an error rather than exiting: the caller decides what a failed
// connection means.
func Init(ctx context.Context, opt Options) (*Dependencies, error) {
	if opt.DSN == "" {
		return nil, fmt.Errorf("infra: DSN is empty")
	}
	if opt.MaxPoolSize <= 0 {
		opt.MaxPoolSize = 10
	}
	if opt.PingTimeout <= 0 {
		opt.PingTimeout = 5 * time.Second
	}

	sqldb := sql.OpenDB(pgdriver.NewConnector(pgdriver.WithDSN(opt.DSN)))
	sqldb.SetMaxOpenConns(opt.MaxPoolSize)
	sqldb.SetMaxIdleConns(opt.MaxPoolSize)

	db := bun.NewDB(sqldb, pgdialect.New())

	pingCtx, cancel := context.WithTimeout(ctx, opt.PingTimeout)
	defer cancel()
	if err := db.PingContext(pingCtx); err != nil {
		// Close the pool we just opened; leaking it on a failed boot is how
		// connection exhaustion happens during a crash loop.
		_ = db.Close()
		return nil, fmt.Errorf("connect database: %w", err)
	}

	return &Dependencies{DB: db}, nil
}
