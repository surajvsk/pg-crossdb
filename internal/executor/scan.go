package executor

import (
	"context"
	"fmt"

	"github.com/jackc/pgx/v5"
	"github.com/surajvsk/pg-crossdb/internal/connector"
	"github.com/surajvsk/pg-crossdb/internal/planner"
	"github.com/surajvsk/pg-crossdb/internal/result"
)

// RemoteScanOperator streams rows from a remote PostgreSQL database using a pgxpool connection.
type RemoteScanOperator struct {
	conn   connector.Connector
	plan   *planner.PhysicalRemoteScan
	schema []planner.ColumnSchema
	rows   pgx.Rows
}

func NewRemoteScanOperator(conn connector.Connector, plan *planner.PhysicalRemoteScan) *RemoteScanOperator {
	return &RemoteScanOperator{
		conn:   conn,
		plan:   plan,
		schema: plan.Schema(),
	}
}

func (s *RemoteScanOperator) Open(ctx context.Context) error {
	rows, err := s.conn.Query(ctx, s.plan.RemoteSQL, s.plan.RemoteArgs...)
	if err != nil {
		return result.NewError("08006",
			fmt.Sprintf("remote scan on %s.%s.%s failed: %v",
				s.plan.DatabaseAlias, s.plan.SchemaName, s.plan.TableName, err),
		)
	}
	s.rows = rows
	return nil
}

func (s *RemoteScanOperator) Next(ctx context.Context) (Row, bool, error) {
	if s.rows == nil {
		return nil, false, nil
	}
	if err := ctx.Err(); err != nil {
		return nil, false, result.QueryCanceledError("remote scan canceled")
	}
	if !s.rows.Next() {
		if err := s.rows.Err(); err != nil {
			return nil, false, result.NewError("08006",
				fmt.Sprintf("remote scan iteration on %s failed: %v", s.plan.DatabaseAlias, err),
			)
		}
		return nil, false, nil
	}
	vals, err := s.rows.Values()
	if err != nil {
		return nil, false, result.InternalError(fmt.Sprintf("decode remote row from %s: %v", s.plan.DatabaseAlias, err))
	}
	return Row(vals), true, nil
}

func (s *RemoteScanOperator) Schema() []planner.ColumnSchema { return s.schema }

func (s *RemoteScanOperator) Close() error {
	if s.rows != nil {
		s.rows.Close()
		s.rows = nil
	}
	return nil
}

// MemoryScanOperator is an in-memory Operator useful for unit testing joins, filters, and sorts.
type MemoryScanOperator struct {
	schema []planner.ColumnSchema
	rows   []Row
	idx    int
}

func NewMemoryScanOperator(schema []planner.ColumnSchema, rows []Row) *MemoryScanOperator {
	return &MemoryScanOperator{schema: schema, rows: rows}
}

func (m *MemoryScanOperator) Open(context.Context) error {
	m.idx = 0
	return nil
}

func (m *MemoryScanOperator) Next(context.Context) (Row, bool, error) {
	if m.idx >= len(m.rows) {
		return nil, false, nil
	}
	r := m.rows[m.idx]
	m.idx++
	return r, true, nil
}

func (m *MemoryScanOperator) Schema() []planner.ColumnSchema { return m.schema }
func (m *MemoryScanOperator) Close() error                   { return nil }
