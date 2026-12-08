package executor

import (
	"context"
	"fmt"
	"sync/atomic"

	"github.com/surajvsk/pg-crossdb/internal/connector"
	"github.com/surajvsk/pg-crossdb/internal/planner"
	"github.com/surajvsk/pg-crossdb/internal/result"
)

const DefaultMemoryLimitBytes int64 = 256 * 1024 * 1024 // 256 MiB per query

// Row represents a single tuple flowing through physical execution operators.
type Row []any

// Operator implements the pull-based Volcano iterator execution model.
type Operator interface {
	Open(ctx context.Context) error
	Next(ctx context.Context) (Row, bool, error)
	Schema() []planner.ColumnSchema
	Close() error
}

// MemoryTracker enforces a per-query memory ceiling for materializing operators (HashJoin, Sort).
type MemoryTracker struct {
	limit int64
	used  atomic.Int64
}

func NewMemoryTracker(limitBytes int64) *MemoryTracker {
	if limitBytes <= 0 {
		limitBytes = DefaultMemoryLimitBytes
	}
	return &MemoryTracker{limit: limitBytes}
}

func (m *MemoryTracker) Add(bytes int64) error {
	if m == nil || bytes <= 0 {
		return nil
	}
	if m.used.Add(bytes) > m.limit {
		return result.NewError("53200",
			fmt.Sprintf("query exceeded memory limit of %d bytes", m.limit),
		)
	}
	return nil
}

func estimateRowBytes(row Row) int64 {
	var total int64 = 64 + int64(len(row))*24
	for _, v := range row {
		switch val := v.(type) {
		case string:
			total += int64(len(val))
		case []byte:
			total += int64(len(val))
		}
	}
	return total
}

// Executor builds and runs physical execution operator trees.
type Executor struct {
	connMgr     *connector.Manager
	memoryLimit int64
}

func NewExecutor(connMgr *connector.Manager, memoryLimitBytes int64) *Executor {
	if memoryLimitBytes <= 0 {
		memoryLimitBytes = DefaultMemoryLimitBytes
	}
	return &Executor{
		connMgr:     connMgr,
		memoryLimit: memoryLimitBytes,
	}
}

// Execute runs plan to completion and returns a PostgreSQL-compatible ResultSet.
func (e *Executor) Execute(ctx context.Context, plan planner.PhysicalPlan) (*result.ResultSet, error) {
	mem := NewMemoryTracker(e.memoryLimit)
	op, err := e.BuildOperator(plan, mem)
	if err != nil {
		return nil, err
	}

	if err := op.Open(ctx); err != nil {
		_ = op.Close()
		return nil, err
	}
	defer op.Close()

	schema := op.Schema()
	cols := make([]result.Column, len(schema))
	for i, c := range schema {
		name := c.OutputName
		if name == "" {
			name = c.ColumnName
		}
		cols[i] = result.Column{
			Name:    name,
			TypeOID: c.TypeOID,
		}
	}

	var rows [][]any
	for {
		if err := ctx.Err(); err != nil {
			return nil, result.QueryCanceledError("query canceled or timed out")
		}
		row, ok, err := op.Next(ctx)
		if err != nil {
			return nil, err
		}
		if !ok {
			break
		}
		if err := mem.Add(estimateRowBytes(row)); err != nil {
			return nil, err
		}
		rows = append(rows, []any(row))
	}

	return &result.ResultSet{
		Columns:    cols,
		Rows:       rows,
		CommandTag: fmt.Sprintf("SELECT %d", len(rows)),
	}, nil
}

// BuildOperator constructs the concrete Operator tree for a PhysicalPlan.
func (e *Executor) BuildOperator(plan planner.PhysicalPlan, mem *MemoryTracker) (Operator, error) {
	switch p := plan.(type) {
	case *planner.PhysicalRemoteScan:
		if e.connMgr == nil {
			return nil, result.InternalError("connector manager is not initialized")
		}
		conn, ok := e.connMgr.Get(p.DatabaseAlias)
		if !ok {
			return nil, result.NewError("3D000", fmt.Sprintf("unknown database alias %q", p.DatabaseAlias))
		}
		return NewRemoteScanOperator(conn, p), nil

	case *planner.PhysicalFilter:
		in, err := e.BuildOperator(p.Input, mem)
		if err != nil {
			return nil, err
		}
		return NewFilterOperator(in, p.Predicate), nil

	case *planner.PhysicalProject:
		in, err := e.BuildOperator(p.Input, mem)
		if err != nil {
			return nil, err
		}
		return NewProjectionOperator(in, p.Columns), nil

	case *planner.PhysicalHashJoin:
		left, err := e.BuildOperator(p.Left, mem)
		if err != nil {
			return nil, err
		}
		right, err := e.BuildOperator(p.Right, mem)
		if err != nil {
			return nil, err
		}
		return NewHashJoinOperator(p.JoinType, left, right, p.LeftKey, p.RightKey, p.Residual, mem), nil

	case *planner.PhysicalNestedLoopJoin:
		left, err := e.BuildOperator(p.Left, mem)
		if err != nil {
			return nil, err
		}
		right, err := e.BuildOperator(p.Right, mem)
		if err != nil {
			return nil, err
		}
		return NewNestedLoopJoinOperator(p.JoinType, left, right, p.Condition, mem), nil

	case *planner.PhysicalSort:
		in, err := e.BuildOperator(p.Input, mem)
		if err != nil {
			return nil, err
		}
		return NewSortOperator(in, p.OrderBy, mem), nil

	case *planner.PhysicalLimit:
		in, err := e.BuildOperator(p.Input, mem)
		if err != nil {
			return nil, err
		}
		return NewLimitOperator(in, p.Limit, p.Offset), nil

	case *planner.PhysicalAggregate:
		in, err := e.BuildOperator(p.Input, mem)
		if err != nil {
			return nil, err
		}
		return NewAggregateOperator(in, p.GroupBy, p.Outputs, p.Having, mem), nil

	case *planner.PhysicalDistinct:
		in, err := e.BuildOperator(p.Input, mem)
		if err != nil {
			return nil, err
		}
		return NewDistinctOperator(in, mem), nil

	default:
		return nil, result.InternalError(fmt.Sprintf("unsupported physical plan node %T", plan))
	}
}
