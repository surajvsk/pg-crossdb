package executor

import (
	"context"
	"sort"

	"github.com/surajvsk/pg-crossdb/internal/parser"
	"github.com/surajvsk/pg-crossdb/internal/planner"
)

// SortOperator materializes and stably sorts rows according to ORDER BY items.
type SortOperator struct {
	input   Operator
	orderBy []parser.OrderByItem
	mem     *MemoryTracker

	rows []Row
	idx  int
}

func NewSortOperator(input Operator, orderBy []parser.OrderByItem, mem *MemoryTracker) *SortOperator {
	return &SortOperator{
		input:   input,
		orderBy: orderBy,
		mem:     mem,
	}
}

func (s *SortOperator) Open(ctx context.Context) error {
	if err := s.input.Open(ctx); err != nil {
		return err
	}
	defer s.input.Close()

	s.rows = nil
	for {
		row, ok, err := s.input.Next(ctx)
		if err != nil {
			return err
		}
		if !ok {
			break
		}
		if err := s.mem.Add(estimateRowBytes(row)); err != nil {
			return err
		}
		s.rows = append(s.rows, row)
	}

	schema := s.input.Schema()
	var sortErr error
	sort.SliceStable(s.rows, func(i, j int) bool {
		if sortErr != nil {
			return false
		}
		for _, ob := range s.orderBy {
			va, err := EvalExpr(ob.Expr, s.rows[i], schema)
			if err != nil {
				sortErr = err
				return false
			}
			vb, err := EvalExpr(ob.Expr, s.rows[j], schema)
			if err != nil {
				sortErr = err
				return false
			}

			if va == nil && vb == nil {
				continue
			}
			// PostgreSQL defaults: ASC -> NULLS LAST, DESC -> NULLS FIRST.
			nullsFirst := ob.Desc
			if ob.NullsFirst != nil {
				nullsFirst = *ob.NullsFirst
			}
			if va == nil {
				return nullsFirst
			}
			if vb == nil {
				return !nullsFirst
			}

			cmp, err := CompareValues(va, vb)
			if err != nil {
				sortErr = err
				return false
			}
			if cmp == 0 {
				continue
			}
			if ob.Desc {
				return cmp > 0
			}
			return cmp < 0
		}
		return false
	})

	s.idx = 0
	return sortErr
}

func (s *SortOperator) Next(context.Context) (Row, bool, error) {
	if s.idx >= len(s.rows) {
		return nil, false, nil
	}
	r := s.rows[s.idx]
	s.idx++
	return r, true, nil
}

func (s *SortOperator) Schema() []planner.ColumnSchema { return s.input.Schema() }

func (s *SortOperator) Close() error {
	s.rows = nil
	return s.input.Close()
}
