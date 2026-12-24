package postgres

import (
	"context"
	"fmt"
	"time"

	"github.com/jackc/pgx/v5/pgxpool"
)

// Connect opens a pgx pool on the ledger DSN and verifies it can reach the server. The pool is the
// caller's to Close.
func Connect(ctx context.Context, dsn string) (*pgxpool.Pool, error) { return ConnectAs(ctx, dsn, "") }

// ConnectAs is Connect for a process with a name: every connection of the pool, and those opened from its
// configuration, carries app as application_name, unless the DSN (or PGAPPNAME) already chose one. tune has the last
// word on the pool's configuration (a tracer, say).
func ConnectAs(ctx context.Context, dsn, app string, tune ...func(*pgxpool.Config)) (*pgxpool.Pool, error) {
	cfg, err := pgxpool.ParseConfig(dsn)
	if err != nil {
		return nil, fmt.Errorf("postgres: parse dsn: %w", err)
	}
	cfg.MaxConnLifetime = time.Hour
	cfg.HealthCheckPeriod = 30 * time.Second
	if app != "" && cfg.ConnConfig.RuntimeParams["application_name"] == "" {
		cfg.ConnConfig.RuntimeParams["application_name"] = app
	}
	for _, f := range tune {
		f(cfg)
	}
	p, err := pgxpool.NewWithConfig(ctx, cfg)
	if err != nil {
		return nil, fmt.Errorf("postgres: connect: %w", err)
	}
	if err := p.Ping(ctx); err != nil {
		p.Close()
		return nil, fmt.Errorf("postgres: ping: %w", err)
	}
	return p, nil
}
