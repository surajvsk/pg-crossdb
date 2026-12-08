package connector

import (
	"context"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/surajvsk/pg-crossdb/config"
)

// Connector defines the interface for executing queries and health checks
// against a single configured remote database.
type Connector interface {
	Alias() string
	Config() config.DatabaseConfig
	Ping(ctx context.Context) error
	Query(ctx context.Context, sql string, args ...any) (pgx.Rows, error)
	Stats() PoolStats
	Close()
}

// PoolStats captures snapshot metrics for a database connection pool.
type PoolStats struct {
	AcquiredConns int32
	IdleConns     int32
	TotalConns    int32
	MaxConns      int32
}

// HealthStatus represents the health-check outcome for one database alias.
type HealthStatus struct {
	Alias   string
	Healthy bool
	Latency time.Duration
	Err     error
}
