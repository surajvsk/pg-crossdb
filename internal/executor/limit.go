package executor

import (
	"context"

	"github.com/surajvsk/pg-crossdb/internal/planner"
)

// LimitOperator enforces SQL OFFSET and LIMIT clauses.
type LimitOperator struct {
	input   Operator
	limit   *int64
	offset  *int64
	skipped int64
	emitted int64
}

func NewLimitOperator(input Operator, limit, offset *int64) *LimitOperator {
	return &LimitOperator{
		input:  input,
		limit:  limit,
		offset: offset,
	}
}

func (l *LimitOperator) Open(ctx context.Context) error {
	l.skipped = 0
	l.emitted = 0
	return l.input.Open(ctx)
}

func (l *LimitOperator) Next(ctx context.Context) (Row, bool, error) {
	if l.limit != nil && l.emitted >= *l.limit {
		return nil, false, nil
	}

	for l.offset != nil && l.skipped < *l.offset {
		_, ok, err := l.input.Next(ctx)
		if err != nil || !ok {
			return nil, ok, err
		}
		l.skipped++
	}

	row, ok, err := l.input.Next(ctx)
	if err != nil || !ok {
		return nil, ok, err
	}
	l.emitted++
	return row, true, nil
}

func (l *LimitOperator) Schema() []planner.ColumnSchema { return l.input.Schema() }
func (l *LimitOperator) Close() error                   { return l.input.Close() }
