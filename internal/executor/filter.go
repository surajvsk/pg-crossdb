package executor

import (
	"context"

	"github.com/surajvsk/pg-crossdb/internal/parser"
	"github.com/surajvsk/pg-crossdb/internal/planner"
)

// FilterOperator filters rows from its child operator using a boolean predicate.
type FilterOperator struct {
	input     Operator
	predicate parser.Expr
}

func NewFilterOperator(input Operator, predicate parser.Expr) *FilterOperator {
	return &FilterOperator{input: input, predicate: predicate}
}

func (f *FilterOperator) Open(ctx context.Context) error {
	return f.input.Open(ctx)
}

func (f *FilterOperator) Next(ctx context.Context) (Row, bool, error) {
	schema := f.input.Schema()
	for {
		row, ok, err := f.input.Next(ctx)
		if err != nil || !ok {
			return nil, ok, err
		}
		match, err := EvalPredicate(f.predicate, row, schema)
		if err != nil {
			return nil, false, err
		}
		if match {
			return row, true, nil
		}
	}
}

func (f *FilterOperator) Schema() []planner.ColumnSchema { return f.input.Schema() }
func (f *FilterOperator) Close() error                   { return f.input.Close() }
