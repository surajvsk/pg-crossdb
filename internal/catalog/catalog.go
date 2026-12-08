package catalog

import (
	"context"
	"fmt"
	"strings"
	"sync"
	"time"

	"github.com/surajvsk/pg-crossdb/internal/connector"
	"github.com/surajvsk/pg-crossdb/internal/parser"
	"github.com/surajvsk/pg-crossdb/internal/result"
)

// Catalog resolves database aliases, schemas, tables, and column metadata across
// all registered PostgreSQL databases.
type Catalog struct {
	mu        sync.RWMutex
	databases map[string]*DatabaseEntry
	loader    MetadataLoader
	cache     *MetadataCache
}

// NewCatalog initializes a Catalog backed by a connector.Manager.
func NewCatalog(mgr *connector.Manager, loader MetadataLoader, cacheTTL time.Duration) *Catalog {
	if loader == nil {
		loader = PostgresMetadataLoader{}
	}
	cat := &Catalog{
		databases: make(map[string]*DatabaseEntry),
		loader:    loader,
		cache:     NewMetadataCache(cacheTTL),
	}

	if mgr != nil {
		for _, alias := range mgr.Aliases() {
			if conn, ok := mgr.Get(alias); ok {
				schema := conn.Config().Schema
				if schema == "" {
					schema = "public"
				}
				cat.databases[strings.ToLower(alias)] = &DatabaseEntry{
					Alias:         alias,
					DefaultSchema: schema,
					Connector:     conn,
				}
			}
		}
	}

	return cat
}

// RegisterDatabase adds or updates a database alias entry (useful in tests or dynamic setups).
func (c *Catalog) RegisterDatabase(entry *DatabaseEntry) {
	if entry == nil {
		return
	}
	if entry.DefaultSchema == "" {
		entry.DefaultSchema = "public"
	}
	c.mu.Lock()
	c.databases[strings.ToLower(entry.Alias)] = entry
	c.mu.Unlock()
}

// RegisterStaticTable registers an in-memory TableMeta directly into the cache
// (primarily for unit tests that do not require a live PostgreSQL instance).
func (c *Catalog) RegisterStaticTable(tbl *TableMeta) {
	if tbl == nil {
		return
	}
	dbKey := strings.ToLower(tbl.DatabaseAlias)
	schema := tbl.Schema
	if schema == "" {
		schema = "public"
	}

	c.mu.Lock()
	if _, exists := c.databases[dbKey]; !exists {
		c.databases[dbKey] = &DatabaseEntry{
			Alias:         tbl.DatabaseAlias,
			DefaultSchema: schema,
		}
	}
	c.mu.Unlock()

	existing, ok := c.cache.Get(tbl.DatabaseAlias, schema)
	tables := make(map[string]*TableMeta, len(existing)+1)
	if ok {
		for k, v := range existing {
			tables[k] = v
		}
	}
	tables[strings.ToLower(tbl.Name)] = tbl
	c.cache.Set(tbl.DatabaseAlias, schema, tables)
}

// ResolveTable resolves a parsed TableRef (2-part `db.table` or 3-part `db.schema.table`)
// into its TableMeta. In the 2-part form, registered database aliases take precedence
// and the database's configured default schema is used.
func (c *Catalog) ResolveTable(ctx context.Context, ref parser.TableRef) (*TableMeta, error) {
	if ref.Parts < 2 || strings.TrimSpace(ref.Database) == "" {
		return nil, result.NewError("42P01",
			fmt.Sprintf("table %q must be qualified with a registered database alias (e.g. database1.%s)", ref.Table, ref.Table),
		)
	}

	c.mu.RLock()
	entry, ok := c.databases[strings.ToLower(ref.Database)]
	c.mu.RUnlock()
	if !ok {
		return nil, result.NewError("3D000",
			fmt.Sprintf("unknown database alias %q", ref.Database),
		)
	}

	schema := ref.Schema
	if schema == "" {
		schema = entry.DefaultSchema
	}

	tables, err := c.getSchemaTables(ctx, entry, schema)
	if err != nil {
		return nil, err
	}

	tbl, ok := tables[strings.ToLower(ref.Table)]
	if !ok {
		return nil, result.NewError("42P01",
			fmt.Sprintf("relation \"%s.%s.%s\" does not exist", entry.Alias, schema, ref.Table),
		)
	}

	return tbl, nil
}

// RefreshDatabase invalidates cached metadata for a database alias and reloads its default schema.
func (c *Catalog) RefreshDatabase(ctx context.Context, dbAlias string) error {
	c.mu.RLock()
	entry, ok := c.databases[strings.ToLower(dbAlias)]
	c.mu.RUnlock()
	if !ok {
		return result.NewError("3D000", fmt.Sprintf("unknown database alias %q", dbAlias))
	}

	c.cache.InvalidateDatabase(entry.Alias)
	if entry.Connector == nil {
		return nil
	}
	_, err := c.getSchemaTables(ctx, entry, entry.DefaultSchema)
	return err
}

func (c *Catalog) getSchemaTables(ctx context.Context, entry *DatabaseEntry, schema string) (map[string]*TableMeta, error) {
	if tables, ok := c.cache.Get(entry.Alias, schema); ok {
		return tables, nil
	}

	if entry.Connector == nil {
		return map[string]*TableMeta{}, nil
	}

	tables, err := c.loader.LoadSchema(ctx, entry.Connector, schema)
	if err != nil {
		return nil, result.InternalError(fmt.Sprintf("failed to load metadata for %s.%s: %v", entry.Alias, schema, err))
	}

	c.cache.Set(entry.Alias, schema, tables)
	return tables, nil
}
