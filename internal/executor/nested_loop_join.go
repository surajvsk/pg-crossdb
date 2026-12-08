package executor

import (
	"context"

	"github.com/surajvsk/pg-crossdb/internal/parser"
	"github.com/surajvsk/pg-crossdb/internal/planner"
)

// NestedLoopJoinOperator performs a general nested-loop join (INNER JOIN or LEFT JOIN)
// supporting arbitrary non-equi join conditions.
type NestedLoopJoinOperator struct {
	joinType  parser.JoinType
	left      Operator
	right     Operator
	condition parser.Expr
	mem       *MemoryTracker

	schema        []planner.ColumnSchema
	rightWidth    int
	rightRows     []Row
	curLeftRow    Row
	rightIdx      int
	curMatchedAny bool
}

func NewNestedLoopJoinOperator(
	joinType parser.JoinType,
	left, right Operator,
	condition parser.Expr,
	mem *MemoryTracker,
) *NestedLoopJoinOperator {
	ls := left.Schema()
	rs := right.Schema()
	schema := make([]planner.ColumnSchema, 0, len(ls)+len(rs))
	schema = append(schema, ls...)
	schema = append(schema, rs...)

	return &NestedLoopJoinOperator{
		joinType:   joinType,
		left:       left,
		right:      right,
		condition:  condition,
		mem:        mem,
		schema:     schema,
		rightWidth: len(rs),
	}
}

func (n *NestedLoopJoinOperator) Open(ctx context.Context) error {
	if err := n.right.Open(ctx); err != nil {
		return err
	}
	defer n.right.Close()

	n.rightRows = nil
	for {
		row, ok, err := n.right.Next(ctx)
		if err != nil {
			return err
		}
		if !ok {
			break
		}
		if err := n.mem.Add(estimateRowBytes(row)); err != nil {
			return err
		}
		n.rightRows = append(n.rightRows, row)
	}

	return n.left.Open(ctx)
}

func (n *NestedLoopJoinOperator) Next(ctx context.Context) (Row, bool, error) {
	for {
		if n.curLeftRow != nil {
			for n.rightIdx < len(n.rightRows) {
				rightRow := n.rightRows[n.rightIdx]
				n.rightIdx++

				combined := concatRows(n.curLeftRow, rightRow)
				match, err := EvalPredicate(n.condition, combined, n.schema)
				if err != nil {
					return nil, false, err
				}
				if match {
					n.curMatchedAny = true
					return combined, true, nil
				}
			}

			if n.joinType == parser.JoinLeft && !n.curMatchedAny {
				out := concatRows(n.curLeftRow, make(Row, n.rightWidth))
				n.curLeftRow = nil
				return out, true, nil
			}
		}

		leftRow, ok, err := n.left.Next(ctx)
		if err != nil || !ok {
			n.curLeftRow = nil
			return nil, ok, err
		}
		n.curLeftRow = leftRow
		n.rightIdx = 0
		n.curMatchedAny = false
	}
}

func (n *NestedLoopJoinOperator) Schema() []planner.ColumnSchema { return n.schema }

func (n *NestedLoopJoinOperator) Close() error {
	n.rightRows = nil
	errL := n.left.Close()
	errR := n.right.Close()
	if errL != nil {
		return errL
	}
	return errR
}
