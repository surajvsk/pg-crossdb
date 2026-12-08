package executor

import (
	"context"

	"github.com/surajvsk/pg-crossdb/internal/planner"
	"github.com/surajvsk/pg-crossdb/internal/validator"
)

// ProjectionOperator evaluates and selects output columns from its child operator.
type ProjectionOperator struct {
	input   Operator
	columns []validator.BoundColumn
	schema  []planner.ColumnSchema
}

func NewProjectionOperator(input Operator, columns []validator.BoundColumn) *ProjectionOperator {
	schema := make([]planner.ColumnSchema, len(columns))
	for i, c := range columns {
		schema[i] = planner.ColumnSchema{
			TableAlias: c.TableAlias,
			ColumnName: c.Column.Name,
			OutputName: c.OutputName,
			TypeOID:    c.Column.TypeOID,
		}
	}
	return &ProjectionOperator{
		input:   input,
		columns: columns,
		schema:  schema,
	}
}

func (p *ProjectionOperator) Open(ctx context.Context) error {
	return p.input.Open(ctx)
}

func (p *ProjectionOperator) Next(ctx context.Context) (Row, bool, error) {
	inRow, ok, err := p.input.Next(ctx)
	if err != nil || !ok {
		return nil, ok, err
	}

	inSchema := p.input.Schema()
	out := make(Row, len(p.columns))
	for i, col := range p.columns {
		val, err := EvalExpr(col.Expr, inRow, inSchema)
		if err != nil {
			return nil, false, err
		}
		out[i] = val
	}
	return out, true, nil
}

func (p *ProjectionOperator) Schema() []planner.ColumnSchema { return p.schema }
func (p *ProjectionOperator) Close() error                   { return p.input.Close() }
