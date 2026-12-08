package connector

import (
	"context"
	"fmt"
	"net/url"
	"strconv"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"
	"github.com/surajvsk/pg-crossdb/config"
)

// PostgresConnector manages an independent pgxpool.Pool for a single PostgreSQL database.
type PostgresConnector struct {
	alias string
	cfg   config.DatabaseConfig
	pool  *pgxpool.Pool
}

// NewPostgresConnector initializes a connection pool for the given database configuration
// and verifies connectivity with a Ping before returning.
func NewPostgresConnector(ctx context.Context, dbCfg config.DatabaseConfig) (*PostgresConnector, error) {
	poolCfg, err := buildPoolConfig(dbCfg)
	if err != nil {
		return nil, fmt.Errorf("configure pool for database %q: %w", dbCfg.Alias, err)
	}

	pool, err := pgxpool.NewWithConfig(ctx, poolCfg)
	if err != nil {
		return nil, fmt.Errorf("create pool for database %q (%s:%d/%s): %w",
			dbCfg.Alias, dbCfg.Host, dbCfg.Port, dbCfg.Database, err)
	}

	if err := pool.Ping(ctx); err != nil {
		pool.Close()
		return nil, fmt.Errorf("ping database %q (%s:%d/%s): %w",
			dbCfg.Alias, dbCfg.Host, dbCfg.Port, dbCfg.Database, err)
	}

	return &PostgresConnector{
		alias: dbCfg.Alias,
		cfg:   dbCfg,
		pool:  pool,
	}, nil
}

func buildPoolConfig(dbCfg config.DatabaseConfig) (*pgxpool.Config, error) {
	u := &url.URL{
		Scheme: "postgres",
		Host:   fmt.Sprintf("%s:%d", dbCfg.Host, dbCfg.Port),
		Path:   "/" + dbCfg.Database,
	}
	q := u.Query()
	if dbCfg.SSLMode != "" {
		q.Set("sslmode", dbCfg.SSLMode)
	}
	q.Set("pool_max_conns", strconv.FormatInt(int64(dbCfg.MaxConnections), 10))
	u.RawQuery = q.Encode()

	poolCfg, err := pgxpool.ParseConfig(u.String())
	if err != nil {
		return nil, err
	}

	// Set credentials directly on ConnConfig so passwords are never embedded in URL strings.
	poolCfg.ConnConfig.User = dbCfg.Username
	poolCfg.ConnConfig.Password = dbCfg.Password()
	poolCfg.MaxConns = dbCfg.MaxConnections
	return poolCfg, nil
}

// Alias returns the configured database alias.
func (p *PostgresConnector) Alias() string {
	return p.alias
}

// Config returns the database configuration for this connector.
func (p *PostgresConnector) Config() config.DatabaseConfig {
	return p.cfg
}

// Ping checks whether the remote PostgreSQL database is reachable.
func (p *PostgresConnector) Ping(ctx context.Context) error {
	return p.pool.Ping(ctx)
}

// Query executes a parameterized SQL query against the remote PostgreSQL pool.
func (p *PostgresConnector) Query(ctx context.Context, sql string, args ...any) (pgx.Rows, error) {
	return p.pool.Query(ctx, sql, args...)
}

// Stats returns a snapshot of the underlying pgxpool statistics.
func (p *PostgresConnector) Stats() PoolStats {
	s := p.pool.Stat()
	return PoolStats{
		AcquiredConns: s.AcquiredConns(),
		IdleConns:     s.IdleConns(),
		TotalConns:    s.TotalConns(),
		MaxConns:      s.MaxConns(),
	}
}

// Close shuts down the underlying connection pool.
func (p *PostgresConnector) Close() {
	if p.pool != nil {
		p.pool.Close()
	}
}
