package connector

import (
	"context"
	"fmt"
	"log/slog"
	"sort"
	"strings"
	"sync"
	"time"

	"github.com/surajvsk/pg-crossdb/config"
)

// Factory constructs a Connector for a DatabaseConfig.
type Factory func(ctx context.Context, dbCfg config.DatabaseConfig) (Connector, error)

// Manager owns independent connection pools for all configured databases.
type Manager struct {
	mu         sync.RWMutex
	connectors map[string]Connector
	logger     *slog.Logger
}

// DefaultFactory builds the appropriate Connector based on DatabaseConfig.Driver.
func DefaultFactory(ctx context.Context, dbCfg config.DatabaseConfig) (Connector, error) {
	switch strings.ToLower(dbCfg.Driver) {
	case "postgres":
		return NewPostgresConnector(ctx, dbCfg)
	default:
		return nil, fmt.Errorf("unsupported database driver %q for alias %q", dbCfg.Driver, dbCfg.Alias)
	}
}

// NewManager initializes independent connectors for every database in cfg.
// If any database fails to initialize, all previously opened pools are closed
// and an error is returned (fail-fast startup).
func NewManager(ctx context.Context, cfg *config.Config, logger *slog.Logger, factory Factory) (*Manager, error) {
	if cfg == nil {
		return nil, fmt.Errorf("config must not be nil")
	}
	if factory == nil {
		factory = DefaultFactory
	}
	if logger == nil {
		logger = slog.Default()
	}

	m := &Manager{
		connectors: make(map[string]Connector, len(cfg.Databases)),
		logger:     logger,
	}

	for _, alias := range cfg.SortedAliases() {
		dbCfg := cfg.Databases[alias]
		conn, err := factory(ctx, dbCfg)
		if err != nil {
			m.CloseAll()
			return nil, fmt.Errorf("initialize database %q: %w", alias, err)
		}
		m.connectors[strings.ToLower(alias)] = conn
		logger.Info("database connected",
			"alias", alias,
			"host", dbCfg.Host,
			"port", dbCfg.Port,
			"database", dbCfg.Database,
			"schema", dbCfg.Schema,
			"max_connections", dbCfg.MaxConnections,
		)
	}

	return m, nil
}

// Get returns the Connector for the given alias (case-insensitive).
func (m *Manager) Get(alias string) (Connector, bool) {
	m.mu.RLock()
	defer m.mu.RUnlock()
	c, ok := m.connectors[strings.ToLower(strings.TrimSpace(alias))]
	return c, ok
}

// Aliases returns all registered database aliases in sorted order.
func (m *Manager) Aliases() []string {
	m.mu.RLock()
	defer m.mu.RUnlock()
	aliases := make([]string, 0, len(m.connectors))
	for _, c := range m.connectors {
		aliases = append(aliases, c.Alias())
	}
	sort.Strings(aliases)
	return aliases
}

// HealthCheck pings all registered databases concurrently and returns their statuses.
func (m *Manager) HealthCheck(ctx context.Context) []HealthStatus {
	m.mu.RLock()
	conns := make([]Connector, 0, len(m.connectors))
	for _, c := range m.connectors {
		conns = append(conns, c)
	}
	m.mu.RUnlock()

	results := make([]HealthStatus, len(conns))
	var wg sync.WaitGroup
	for i, conn := range conns {
		wg.Add(1)
		go func(idx int, c Connector) {
			defer wg.Done()
			start := time.Now()
			err := c.Ping(ctx)
			results[idx] = HealthStatus{
				Alias:   c.Alias(),
				Healthy: err == nil,
				Latency: time.Since(start),
				Err:     err,
			}
		}(i, conn)
	}
	wg.Wait()

	sort.Slice(results, func(i, j int) bool {
		return results[i].Alias < results[j].Alias
	})
	return results
}

// CloseAll closes every managed database connection pool.
func (m *Manager) CloseAll() {
	m.mu.Lock()
	defer m.mu.Unlock()
	for alias, conn := range m.connectors {
		conn.Close()
		delete(m.connectors, alias)
	}
}
