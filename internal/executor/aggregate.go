package executor

import (
	"context"
	"fmt"
	"math/big"
	"strings"

	"github.com/surajvsk/pg-crossdb/internal/parser"
	"github.com/surajvsk/pg-crossdb/internal/planner"
	"github.com/surajvsk/pg-crossdb/internal/validator"
)

// AggregateOperator performs hash-based GROUP BY aggregation (COUNT, SUM, AVG, MIN, MAX)
// and optional HAVING filtering.
type AggregateOperator struct {
	input   Operator
	groupBy []parser.Expr
	outputs []validator.BoundColumn
	having  parser.Expr
	mem     *MemoryTracker

	schema []planner.ColumnSchema
	rows   []Row
	idx    int
}

func NewAggregateOperator(
	input Operator,
	groupBy []parser.Expr,
	outputs []validator.BoundColumn,
	having parser.Expr,
	mem *MemoryTracker,
) *AggregateOperator {
	schema := make([]planner.ColumnSchema, len(outputs))
	for i, c := range outputs {
		schema[i] = planner.ColumnSchema{
			TableAlias: c.TableAlias,
			ColumnName: c.Column.Name,
			OutputName: c.OutputName,
			TypeOID:    c.Column.TypeOID,
		}
	}
	return &AggregateOperator{
		input:   input,
		groupBy: groupBy,
		outputs: outputs,
		having:  having,
		mem:     mem,
		schema:  schema,
	}
}

type aggAccumulator struct {
	fc       parser.FuncCallExpr
	count    int64
	sum      *big.Rat
	hasSum   bool
	minVal   any
	maxVal   any
	distinct map[string]struct{}
}

func newAggAccumulator(fc parser.FuncCallExpr) *aggAccumulator {
	acc := &aggAccumulator{fc: fc}
	if fc.Distinct {
		acc.distinct = make(map[string]struct{})
	}
	return acc
}

func (a *aggAccumulator) add(row Row, schema []planner.ColumnSchema) error {
	if a.fc.Star {
		a.count++
		return nil
	}

	val, err := EvalExpr(a.fc.Args[0], row, schema)
	if err != nil {
		return err
	}
	if val == nil {
		return nil // SQL aggregates ignore NULLs
	}

	if a.fc.Distinct {
		k, ok := NormalizeJoinKey(val)
		if !ok {
			return nil
		}
		if _, seen := a.distinct[k]; seen {
			return nil
		}
		a.distinct[k] = struct{}{}
	}

	switch a.fc.Name {
	case "COUNT":
		a.count++

	case "SUM", "AVG":
		r, ok := toBigRat(val)
		if !ok {
			return fmt.Errorf("%s() expected numeric value, got %T", a.fc.Name, val)
		}
		if a.sum == nil {
			a.sum = new(big.Rat)
		}
		a.sum.Add(a.sum, r)
		a.hasSum = true
		a.count++

	case "MIN":
		if a.minVal == nil {
			a.minVal = val
		} else {
			cmp, err := CompareValues(val, a.minVal)
			if err != nil {
				return err
			}
			if cmp < 0 {
				a.minVal = val
			}
		}

	case "MAX":
		if a.maxVal == nil {
			a.maxVal = val
		} else {
			cmp, err := CompareValues(val, a.maxVal)
			if err != nil {
				return err
			}
			if cmp > 0 {
				a.maxVal = val
			}
		}
	}

	return nil
}

func (a *aggAccumulator) result() any {
	switch a.fc.Name {
	case "COUNT":
		return a.count
	case "SUM":
		if !a.hasSum {
			return nil
		}
		return new(big.Rat).Set(a.sum)
	case "AVG":
		if !a.hasSum || a.count == 0 {
			return nil
		}
		return new(big.Rat).Quo(a.sum, new(big.Rat).SetInt64(a.count))
	case "MIN":
		return a.minVal
	case "MAX":
		return a.maxVal
	default:
		return nil
	}
}

type groupState struct {
	sampleRow Row
	aggs      map[string]*aggAccumulator // keyed by FuncCallExpr.String()
}

func collectAggCalls(expr parser.Expr, out map[string]parser.FuncCallExpr) {
	if expr == nil {
		return
	}
	switch e := expr.(type) {
	case parser.FuncCallExpr:
		out[e.String()] = e
	case parser.UnaryExpr:
		collectAggCalls(e.Expr, out)
	case parser.BinaryExpr:
		collectAggCalls(e.Left, out)
		collectAggCalls(e.Right, out)
	case parser.InExpr:
		collectAggCalls(e.Expr, out)
		for _, item := range e.List {
			collectAggCalls(item, out)
		}
	}
}

func (a *AggregateOperator) Open(ctx context.Context) error {
	if err := a.input.Open(ctx); err != nil {
		return err
	}
	defer a.input.Close()

	inSchema := a.input.Schema()

	aggCalls := make(map[string]parser.FuncCallExpr)
	for _, out := range a.outputs {
		collectAggCalls(out.Expr, aggCalls)
	}
	collectAggCalls(a.having, aggCalls)

	newGroup := func(sample Row) *groupState {
		aggs := make(map[string]*aggAccumulator, len(aggCalls))
		for k, fc := range aggCalls {
			aggs[k] = newAggAccumulator(fc)
		}
		return &groupState{sampleRow: sample, aggs: aggs}
	}

	groups := make(map[string]*groupState)
	var groupOrder []string

	for {
		row, ok, err := a.input.Next(ctx)
		if err != nil {
			return err
		}
		if !ok {
			break
		}

		key, err := buildGroupKey(a.groupBy, row, inSchema)
		if err != nil {
			return err
		}

		gs, exists := groups[key]
		if !exists {
			if err := a.mem.Add(estimateRowBytes(row) + 128); err != nil {
				return err
			}
			gs = newGroup(row)
			groups[key] = gs
			groupOrder = append(groupOrder, key)
		}

		for _, acc := range gs.aggs {
			if err := acc.add(row, inSchema); err != nil {
				return err
			}
		}
	}

	// Global aggregate without GROUP BY always returns 1 row even if input is empty (e.g. COUNT(*) = 0).
	if len(a.groupBy) == 0 && len(groupOrder) == 0 {
		gs := newGroup(make(Row, len(inSchema)))
		groups[""] = gs
		groupOrder = append(groupOrder, "")
	}

	a.rows = nil
	for _, key := range groupOrder {
		gs := groups[key]

		if a.having != nil {
			keep, err := evalHaving(a.having, gs, inSchema, a.outputs)
			if err != nil {
				return err
			}
			if !keep {
				continue
			}
		}

		outRow := make(Row, len(a.outputs))
		for i, col := range a.outputs {
			val, err := evalAggExpr(col.Expr, gs, inSchema, a.outputs)
			if err != nil {
				return err
			}
			outRow[i] = val
		}
		a.rows = append(a.rows, outRow)
	}

	a.idx = 0
	return nil
}

func buildGroupKey(groupBy []parser.Expr, row Row, schema []planner.ColumnSchema) (string, error) {
	if len(groupBy) == 0 {
		return "", nil
	}
	parts := make([]string, len(groupBy))
	for i, expr := range groupBy {
		v, err := EvalExpr(expr, row, schema)
		if err != nil {
			return "", err
		}
		if v == nil {
			parts[i] = "<NULL>"
		} else if k, ok := NormalizeJoinKey(v); ok {
			parts[i] = k
		} else {
			parts[i] = fmt.Sprint(v)
		}
	}
	return strings.Join(parts, "\x00"), nil
}

func evalHaving(expr parser.Expr, gs *groupState, inSchema []planner.ColumnSchema, outputs []validator.BoundColumn) (bool, error) {
	val, err := evalAggExpr(expr, gs, inSchema, outputs)
	if err != nil {
		return false, err
	}
	if val == nil {
		return false, nil
	}
	b, ok := val.(bool)
	if !ok {
		return false, fmt.Errorf("HAVING expression did not evaluate to boolean (got %T)", val)
	}
	return b, nil
}

func evalAggExpr(expr parser.Expr, gs *groupState, inSchema []planner.ColumnSchema, outputs []validator.BoundColumn) (any, error) {
	switch e := expr.(type) {
	case parser.FuncCallExpr:
		if acc, ok := gs.aggs[e.String()]; ok {
			return acc.result(), nil
		}
		return nil, fmt.Errorf("aggregate %s not computed", e.String())

	case parser.ColumnRef:
		// Support output aliases in HAVING (e.g. HAVING total_orders > 1)
		if e.Table == "" {
			for _, out := range outputs {
				if strings.EqualFold(out.OutputName, e.Column) {
					if fc, ok := out.Expr.(parser.FuncCallExpr); ok {
						if acc, exists := gs.aggs[fc.String()]; exists {
							return acc.result(), nil
						}
					}
				}
			}
		}
		return EvalExpr(e, gs.sampleRow, inSchema)

	case parser.Literal:
		return EvalExpr(e, gs.sampleRow, inSchema)

	case parser.UnaryExpr:
		val, err := evalAggExpr(e.Expr, gs, inSchema, outputs)
		if err != nil {
			return nil, err
		}
		switch e.Op {
		case "IS NULL":
			return val == nil, nil
		case "IS NOT NULL":
			return val != nil, nil
		case "NOT":
			if val == nil {
				return nil, nil
			}
			b, ok := val.(bool)
			if !ok {
				return nil, fmt.Errorf("NOT requires boolean operand")
			}
			return !b, nil
		default:
			return nil, fmt.Errorf("unsupported unary operator %q in aggregate expression", e.Op)
		}

	case parser.BinaryExpr:
		if e.Op == "AND" {
			lv, err := evalAggExpr(e.Left, gs, inSchema, outputs)
			if err != nil {
				return nil, err
			}
			if b, ok := lv.(bool); ok && !b {
				return false, nil
			}
			rv, err := evalAggExpr(e.Right, gs, inSchema, outputs)
			if err != nil {
				return nil, err
			}
			if b, ok := rv.(bool); ok && !b {
				return false, nil
			}
			if lv == nil || rv == nil {
				return nil, nil
			}
			return true, nil
		}
		if e.Op == "OR" {
			lv, err := evalAggExpr(e.Left, gs, inSchema, outputs)
			if err != nil {
				return nil, err
			}
			if b, ok := lv.(bool); ok && b {
				return true, nil
			}
			rv, err := evalAggExpr(e.Right, gs, inSchema, outputs)
			if err != nil {
				return nil, err
			}
			if b, ok := rv.(bool); ok && b {
				return true, nil
			}
			if lv == nil || rv == nil {
				return nil, nil
			}
			return false, nil
		}

		lv, err := evalAggExpr(e.Left, gs, inSchema, outputs)
		if err != nil {
			return nil, err
		}
		rv, err := evalAggExpr(e.Right, gs, inSchema, outputs)
		if err != nil {
			return nil, err
		}
		if lv == nil || rv == nil {
			return nil, nil
		}
		cmp, err := CompareValues(lv, rv)
		if err != nil {
			return nil, err
		}
		switch e.Op {
		case "=":
			return cmp == 0, nil
		case "!=":
			return cmp != 0, nil
		case "<":
			return cmp < 0, nil
		case "<=":
			return cmp <= 0, nil
		case ">":
			return cmp > 0, nil
		case ">=":
			return cmp >= 0, nil
		default:
			return nil, fmt.Errorf("unsupported operator %q in HAVING", e.Op)
		}

	default:
		return EvalExpr(expr, gs.sampleRow, inSchema)
	}
}

func (a *AggregateOperator) Next(context.Context) (Row, bool, error) {
	if a.idx >= len(a.rows) {
		return nil, false, nil
	}
	r := a.rows[a.idx]
	a.idx++
	return r, true, nil
}

func (a *AggregateOperator) Schema() []planner.ColumnSchema { return a.schema }

func (a *AggregateOperator) Close() error {
	a.rows = nil
	return a.input.Close()
}
