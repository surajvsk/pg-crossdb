package catalog

import (
	"context"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/surajvsk/pg-crossdb/config"
	"github.com/surajvsk/pg-crossdb/internal/connector"
	"github.com/surajvsk/pg-crossdb/internal/parser"
	"github.com/surajvsk/pg-crossdb/internal/result"
)

type stubConnector struct {
	alias string
	cfg   config.DatabaseConfig
}

func (s *stubConnector) Alias() string                                           { return s.alias }
func (s *stubConnector) Config() config.DatabaseConfig                           { return s.cfg }
func (s *stubConnector) Ping(context.Context) error                              { return nil }
func (s *stubConnector) Query(context.Context, string, ...any) (pgx.Rows, error) { return nil, nil }
func (s *stubConnector) Stats() connector.PoolStats                              { return connector.PoolStats{} }
func (s *stubConnector) Close()                                                  {}

type stubLoader struct {
	calls atomic.Int32
	data  map[string]map[string]*TableMeta // key: "alias.schema"
}

func (l *stubLoader) LoadSchema(_ context.Context, conn connector.Connector, schema string) (map[string]*TableMeta, error) {
	l.calls.Add(1)
	key := strings.ToLower(conn.Alias() + "." + schema)
	if tbls, ok := l.data[key]; ok {
		return tbls, nil
	}
	return map[string]*TableMeta{}, nil
}

func TestCatalogResolveAndCaching(t *testing.T) {
	loader := &stubLoader{
		data: map[string]map[string]*TableMeta{
			"database1.public": {
				"users": {
					DatabaseAlias: "database1",
					Schema:        "public",
					Name:          "users",
					Columns: []ColumnMeta{
						{Name: "id", TypeOID: result.OIDInt8},
						{Name: "name", TypeOID: result.OIDVarchar},
					},
				},
			},
			"database1.analytics": {
				"events": {
					DatabaseAlias: "database1",
					Schema:        "analytics",
					Name:          "events",
					Columns:       []ColumnMeta{{Name: "event_id", TypeOID: result.OIDInt8}},
				},
			},
		},
	}

	cat := NewCatalog(nil, loader, time.Minute)
	cat.RegisterDatabase(&DatabaseEntry{
		Alias:         "database1",
		DefaultSchema: "public",
		Connector:     &stubConnector{alias: "database1"},
	})

	ctx := context.Background()

	// 2-part resolution uses default schema ("public")
	tbl, err := cat.ResolveTable(ctx, parser.TableRef{Database: "database1", Table: "users", Parts: 2})
	if err != nil {
		t.Fatalf("ResolveTable 2-part failed: %v", err)
	}
	if tbl.Schema != "public" || tbl.Name != "users" || len(tbl.Columns) != 2 {
		t.Fatalf("unexpected resolved table: %+v", tbl)
	}

	// Second call should hit cache (still 1 loader call)
	if _, err := cat.ResolveTable(ctx, parser.TableRef{Database: "database1", Table: "users", Parts: 2}); err != nil {
		t.Fatalf("cached ResolveTable failed: %v", err)
	}
	if got := loader.calls.Load(); got != 1 {
		t.Errorf("expected 1 loader call (cache hit), got %d", got)
	}

	// 3-part explicit schema resolution
	ev, err := cat.ResolveTable(ctx, parser.TableRef{Database: "database1", Schema: "analytics", Table: "events", Parts: 3})
	if err != nil {
		t.Fatalf("ResolveTable 3-part failed: %v", err)
	}
	if ev.Schema != "analytics" || ev.Name != "events" {
		t.Fatalf("unexpected 3-part table: %+v", ev)
	}

	// RefreshDatabase invalidates cache and reloads
	if err := cat.RefreshDatabase(ctx, "database1"); err != nil {
		t.Fatalf("RefreshDatabase failed: %v", err)
	}
	if got := loader.calls.Load(); got != 3 {
		t.Errorf("expected 3 loader calls after refresh, got %d", got)
	}
}

func TestCatalogResolveErrors(t *testing.T) {
	cat := NewCatalog(nil, &stubLoader{}, time.Minute)
	cat.RegisterStaticTable(&TableMeta{
		DatabaseAlias: "database1",
		Schema:        "public",
		Name:          "users",
	})

	ctx := context.Background()

	if _, err := cat.ResolveTable(ctx, parser.TableRef{Table: "users", Parts: 1}); err == nil {
		t.Errorf("expected error for unqualified 1-part table")
	}
	if _, err := cat.ResolveTable(ctx, parser.TableRef{Database: "unknown_db", Table: "users", Parts: 2}); err == nil {
		t.Errorf("expected error for unknown database alias")
	}
	if _, err := cat.ResolveTable(ctx, parser.TableRef{Database: "database1", Table: "missing_tbl", Parts: 2}); err == nil {
		t.Errorf("expected error for missing table")
	}
}
