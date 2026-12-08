package executor

import (
	"context"
	"fmt"
	"strings"

	"github.com/surajvsk/pg-crossdb/internal/planner"
)

// DistinctOperator eliminates duplicate rows from its child operator.
type DistinctOperator struct {
	input Operator
	mem   *MemoryTracker
	seen  map[string]struct{}
}

func NewDistinctOperator(input Operator, mem *MemoryTracker) *DistinctOperator {
	return &DistinctOperator{
		input: input,
		mem:   mem,
	}
}

func (d *DistinctOperator) Open(ctx context.Context) error {
	d.seen = make(map[string]struct{})
	return d.input.Open(ctx)
}

func (d *DistinctOperator) Next(ctx context.Context) (Row, bool, error) {
	for {
		row, ok, err := d.input.Next(ctx)
		if err != nil || !ok {
			return nil, ok, err
		}

		key := encodeRowKey(row)
		if _, exists := d.seen[key]; exists {
			continue
		}
		if err := d.mem.Add(int64(len(key)) + 32); err != nil {
			return nil, false, err
		}
		d.seen[key] = struct{}{}
		return row, true, nil
	}
}

func encodeRowKey(row Row) string {
	parts := make([]string, len(row))
	for i, v := range row {
		if v == nil {
			parts[i] = "<NULL>"
		} else if k, ok := NormalizeJoinKey(v); ok {
			parts[i] = k
		} else {
			parts[i] = fmt.Sprint(v)
		}
	}
	return strings.Join(parts, "\x00")
}

func (d *DistinctOperator) Schema() []planner.ColumnSchema { return d.input.Schema() }

func (d *DistinctOperator) Close() error {
	d.seen = nil
	return d.input.Close()
}
