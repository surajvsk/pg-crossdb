package connector

import (
	"context"
	"errors"
	"io"
	"log/slog"
	"sync/atomic"
	"testing"

	"github.com/jackc/pgx/v5"
	"github.com/surajvsk/pg-crossdb/config"
)

type fakeConnector struct {
	alias   string
	cfg     config.DatabaseConfig
	pingErr error
	closed  atomic.Bool
}

func (f *fakeConnector) Alias() string                 { return f.alias }
func (f *fakeConnector) Config() config.DatabaseConfig { return f.cfg }
func (f *fakeConnector) Ping(_ context.Context) error  { return f.pingErr }
func (f *fakeConnector) Query(_ context.Context, _ string, _ ...any) (pgx.Rows, error) {
	return nil, errors.New("not implemented in fake")
}
func (f *fakeConnector) Stats() PoolStats { return PoolStats{MaxConns: f.cfg.MaxConnections} }
func (f *fakeConnector) Close()           { f.closed.Store(true) }

func testConfig() *config.Config {
	return &config.Config{
		Databases: map[string]config.DatabaseConfig{
			"database1": {Alias: "database1", Driver: "postgres", Host: "localhost", Port: 5433, Database: "database1", MaxConnections: 10},
			"database2": {Alias: "database2", Driver: "postgres", Host: "localhost", Port: 5433, Database: "database2", MaxConnections: 10},
		},
	}
}

func TestManagerLifecycleAndHealthCheck(t *testing.T) {
	created := map[string]*fakeConnector{}
	factory := func(_ context.Context, dbCfg config.DatabaseConfig) (Connector, error) {
		fc := &fakeConnector{alias: dbCfg.Alias, cfg: dbCfg}
		if dbCfg.Alias == "database2" {
			fc.pingErr = errors.New("connection refused")
		}
		created[dbCfg.Alias] = fc
		return fc, nil
	}

	logger := slog.New(slog.NewTextHandler(io.Discard, nil))
	mgr, err := NewManager(context.Background(), testConfig(), logger, factory)
	if err != nil {
		t.Fatalf("NewManager() unexpected error: %v", err)
	}

	if _, ok := mgr.Get("DATABASE1"); !ok {
		t.Errorf("expected case-insensitive lookup for DATABASE1 to succeed")
	}

	aliases := mgr.Aliases()
	if len(aliases) != 2 || aliases[0] != "database1" || aliases[1] != "database2" {
		t.Errorf("unexpected aliases: %v", aliases)
	}

	statuses := mgr.HealthCheck(context.Background())
	if len(statuses) != 2 {
		t.Fatalf("expected 2 health statuses, got %d", len(statuses))
	}
	if !statuses[0].Healthy || statuses[1].Healthy {
		t.Errorf("expected database1 healthy and database2 unhealthy, got %+v", statuses)
	}

	mgr.CloseAll()
	for alias, fc := range created {
		if !fc.closed.Load() {
			t.Errorf("expected connector %q to be closed after CloseAll()", alias)
		}
	}
}

func TestManagerFailFastClosesPreviousPools(t *testing.T) {
	var first *fakeConnector
	factory := func(_ context.Context, dbCfg config.DatabaseConfig) (Connector, error) {
		if dbCfg.Alias == "database1" {
			first = &fakeConnector{alias: dbCfg.Alias, cfg: dbCfg}
			return first, nil
		}
		return nil, errors.New("db2 unreachable")
	}

	logger := slog.New(slog.NewTextHandler(io.Discard, nil))
	_, err := NewManager(context.Background(), testConfig(), logger, factory)
	if err == nil {
		t.Fatal("expected NewManager() to fail when database2 fails")
	}
	if first == nil || !first.closed.Load() {
		t.Errorf("expected database1 pool to be closed on fail-fast rollback")
	}
}
