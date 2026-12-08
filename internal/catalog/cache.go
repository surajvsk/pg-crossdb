package catalog

import (
	"strings"
	"sync"
	"time"
)

type cacheKey struct {
	dbAlias string
	schema  string
}

type cacheEntry struct {
	tables    map[string]*TableMeta
	expiresAt time.Time
}

// MetadataCache stores remote table metadata per (database_alias, schema) with a TTL.
type MetadataCache struct {
	mu      sync.RWMutex
	ttl     time.Duration
	entries map[cacheKey]cacheEntry
}

// NewMetadataCache creates a cache with the given TTL (defaults to 5 minutes if <= 0).
func NewMetadataCache(ttl time.Duration) *MetadataCache {
	if ttl <= 0 {
		ttl = 5 * time.Minute
	}
	return &MetadataCache{
		ttl:     ttl,
		entries: make(map[cacheKey]cacheEntry),
	}
}

func (c *MetadataCache) Get(dbAlias, schema string) (map[string]*TableMeta, bool) {
	key := cacheKey{
		dbAlias: strings.ToLower(dbAlias),
		schema:  strings.ToLower(schema),
	}
	c.mu.RLock()
	entry, ok := c.entries[key]
	c.mu.RUnlock()
	if !ok || time.Now().After(entry.expiresAt) {
		return nil, false
	}
	return entry.tables, true
}

func (c *MetadataCache) Set(dbAlias, schema string, tables map[string]*TableMeta) {
	key := cacheKey{
		dbAlias: strings.ToLower(dbAlias),
		schema:  strings.ToLower(schema),
	}
	c.mu.Lock()
	c.entries[key] = cacheEntry{
		tables:    tables,
		expiresAt: time.Now().Add(c.ttl),
	}
	c.mu.Unlock()
}

func (c *MetadataCache) InvalidateDatabase(dbAlias string) {
	target := strings.ToLower(dbAlias)
	c.mu.Lock()
	for k := range c.entries {
		if k.dbAlias == target {
			delete(c.entries, k)
		}
	}
	c.mu.Unlock()
}

func (c *MetadataCache) Clear() {
	c.mu.Lock()
	c.entries = make(map[cacheKey]cacheEntry)
	c.mu.Unlock()
}
