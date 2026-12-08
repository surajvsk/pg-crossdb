package catalog

import (
	"context"
	"fmt"
	"strings"

	"github.com/surajvsk/pg-crossdb/internal/connector"
)

// ColumnMeta describes a single column on a remote PostgreSQL table.
type ColumnMeta struct {
	Name       string
	DataType   string
	TypeOID    uint32
	Nullable   bool
	OrdinalPos int
}

// TableMeta describes a resolved table and its columns in a registered database.
type TableMeta struct {
	DatabaseAlias string
	Schema        string
	Name          string
	Columns       []ColumnMeta
	EstimatedRows int64
}

// FindColumn looks up a column by name (case-insensitive).
func (t *TableMeta) FindColumn(name string) (ColumnMeta, bool) {
	target := strings.ToLower(name)
	for _, col := range t.Columns {
		if strings.ToLower(col.Name) == target {
			return col, true
		}
	}
	return ColumnMeta{}, false
}

// MetadataLoader fetches table and column metadata for a schema from a remote connector.
type MetadataLoader interface {
	LoadSchema(ctx context.Context, conn connector.Connector, schema string) (map[string]*TableMeta, error)
}

// PostgresMetadataLoader queries pg_catalog to load table schemas, column OIDs,
// and approximate row counts (pg_class.reltuples).
type PostgresMetadataLoader struct{}

const pgSchemaMetadataQuery = `
SELECT
    c.relname AS table_name,
    COALESCE(GREATEST(c.reltuples::bigint, 0), 0) AS estimated_rows,
    a.attname AS column_name,
    a.atttypid::oid AS type_oid,
    pg_catalog.format_type(a.atttypid, a.atttypmod) AS data_type,
    NOT a.attnotnull AS is_nullable,
    a.attnum AS ordinal_position
FROM pg_catalog.pg_class c
INNER JOIN pg_catalog.pg_namespace n
    ON n.oid = c.relnamespace
INNER JOIN pg_catalog.pg_attribute a
    ON a.attrelid = c.oid
WHERE n.nspname = $1
  AND c.relkind IN ('r', 'p', 'v', 'm', 'f')
  AND a.attnum > 0
  AND NOT a.attisdropped
ORDER BY c.relname, a.attnum;
`

func (PostgresMetadataLoader) LoadSchema(ctx context.Context, conn connector.Connector, schema string) (map[string]*TableMeta, error) {
	rows, err := conn.Query(ctx, pgSchemaMetadataQuery, schema)
	if err != nil {
		return nil, fmt.Errorf("query pg_catalog metadata for %s.%s: %w", conn.Alias(), schema, err)
	}
	defer rows.Close()

	tables := make(map[string]*TableMeta)
	for rows.Next() {
		var (
			tableName  string
			estRows    int64
			colName    string
			typeOID    uint32
			dataType   string
			nullable   bool
			ordinalPos int
		)
		if err := rows.Scan(&tableName, &estRows, &colName, &typeOID, &dataType, &nullable, &ordinalPos); err != nil {
			return nil, fmt.Errorf("scan pg_catalog metadata for %s.%s: %w", conn.Alias(), schema, err)
		}

		key := strings.ToLower(tableName)
		tbl, ok := tables[key]
		if !ok {
			tbl = &TableMeta{
				DatabaseAlias: conn.Alias(),
				Schema:        schema,
				Name:          tableName,
				EstimatedRows: estRows,
			}
			tables[key] = tbl
		}
		tbl.Columns = append(tbl.Columns, ColumnMeta{
			Name:       colName,
			DataType:   dataType,
			TypeOID:    typeOID,
			Nullable:   nullable,
			OrdinalPos: ordinalPos,
		})
	}
	if err := rows.Err(); err != nil {
		return nil, fmt.Errorf("iterate pg_catalog metadata for %s.%s: %w", conn.Alias(), schema, err)
	}

	return tables, nil
}
