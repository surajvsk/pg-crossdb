package executor

import (
	"context"
	"fmt"
	"strings"

	"github.com/jackc/pgx/v5"
	"github.com/surajvsk/pg-crossdb/internal/connector"
	"github.com/surajvsk/pg-crossdb/internal/planner"
	"github.com/surajvsk/pg-crossdb/internal/result"
)

// MaxSemiJoinKeys caps how many distinct build-side keys are pushed down via IN (...).
const MaxSemiJoinKeys = 1000

// RemoteScanOperator streams rows from a remote PostgreSQL database using a pgxpool connection.
type RemoteScanOperator struct {
	conn      connector.Connector
	plan      *planner.PhysicalRemoteScan
	schema    []planner.ColumnSchema
	rows      pgx.Rows
	extraSQL  string
	extraArgs []any
}

func NewRemoteScanOperator(conn connector.Connector, plan *planner.PhysicalRemoteScan) *RemoteScanOperator {
	return &RemoteScanOperator{
		conn:   conn,
		plan:   plan,
		schema: plan.Schema(),
	}
}

// SetSemiJoinFilter injects a parameterized `col IN ($n, ...)` predicate into this remote scan
// before Open() is called, allowing PostgreSQL to use indexes and avoid full table scans.
func (s *RemoteScanOperator) SetSemiJoinFilter(columnName string, values []any) {
	if len(values) == 0 || len(values) > MaxSemiJoinKeys {
		return
	}
	// Do not inject if RemoteSQL already contains LIMIT.
	if strings.Contains(strings.ToUpper(s.plan.RemoteSQL), " LIMIT ") {
		return
	}

	baseArgIdx := len(s.plan.RemoteArgs)
	placeholders := make([]string, len(values))
	for i := range values {
		placeholders[i] = fmt.Sprintf("$%d", baseArgIdx+i+1)
	}

	clause := fmt.Sprintf("%s IN (%s)", planner.QuoteIdent(columnName), strings.Join(placeholders, ", "))
	if strings.Contains(strings.ToUpper(s.plan.RemoteSQL), " WHERE ") {
		s.extraSQL = " AND " + clause
	} else {
		s.extraSQL = " WHERE " + clause
	}
	s.extraArgs = values
}

// EffectiveSQL returns the final SQL and bind arguments that Open() will execute.
func (s *RemoteScanOperator) EffectiveSQL() (string, []any) {
	if s.extraSQL == "" {
		return s.plan.RemoteSQL, s.plan.RemoteArgs
	}
	args := make([]any, 0, len(s.plan.RemoteArgs)+len(s.extraArgs))
	args = append(args, s.plan.RemoteArgs...)
	args = append(args, s.extraArgs...)
	return s.plan.RemoteSQL + s.extraSQL, args
}

func (s *RemoteScanOperator) Open(ctx context.Context) error {
	sqlStr, args := s.EffectiveSQL()
	rows, err := s.conn.Query(ctx, sqlStr, args...)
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
