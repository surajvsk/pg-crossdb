package planner

import (
	"fmt"
	"strings"

	"github.com/surajvsk/pg-crossdb/internal/parser"
)

// BuildPhysicalPlan lowers a LogicalPlan into a PhysicalPlan.
func BuildPhysicalPlan(lp LogicalPlan) (PhysicalPlan, error) {
	switch n := lp.(type) {
	case *LogicalScan:
		return buildRemoteScan(n)

	case *LogicalJoin:
		left, err := BuildPhysicalPlan(n.Left)
		if err != nil {
			return nil, err
		}
		right, err := BuildPhysicalPlan(n.Right)
		if err != nil {
			return nil, err
		}

		// Choose HashJoin when we can extract a cross-side equality key (leftCol = rightCol).
		if lk, rk, residual, ok := extractEquiJoinKeys(n.Condition, left.Schema(), right.Schema()); ok {
			return &PhysicalHashJoin{
				JoinType: n.JoinType,
				Left:     left,
				Right:    right,
				LeftKey:  lk,
				RightKey: rk,
				Residual: residual,
			}, nil
		}

		return &PhysicalNestedLoopJoin{
			JoinType:  n.JoinType,
			Left:      left,
			Right:     right,
			Condition: n.Condition,
		}, nil

	case *LogicalFilter:
		in, err := BuildPhysicalPlan(n.Input)
		if err != nil {
			return nil, err
		}
		return &PhysicalFilter{Input: in, Predicate: n.Predicate}, nil

	case *LogicalSort:
		in, err := BuildPhysicalPlan(n.Input)
		if err != nil {
			return nil, err
		}
		return &PhysicalSort{Input: in, OrderBy: n.OrderBy}, nil

	case *LogicalProject:
		in, err := BuildPhysicalPlan(n.Input)
		if err != nil {
			return nil, err
		}
		return &PhysicalProject{Input: in, Columns: n.Columns}, nil

	case *LogicalLimit:
		in, err := BuildPhysicalPlan(n.Input)
		if err != nil {
			return nil, err
		}
		return &PhysicalLimit{Input: in, Limit: n.Limit, Offset: n.Offset}, nil

	case *LogicalAggregate:
		in, err := BuildPhysicalPlan(n.Input)
		if err != nil {
			return nil, err
		}
		return &PhysicalAggregate{
			Input:   in,
			GroupBy: n.GroupBy,
			Outputs: n.Outputs,
			Having:  n.Having,
		}, nil

	case *LogicalDistinct:
		in, err := BuildPhysicalPlan(n.Input)
		if err != nil {
			return nil, err
		}
		return &PhysicalDistinct{Input: in}, nil

	default:
		return nil, fmt.Errorf("unsupported logical plan node %T", lp)
	}
}

func buildRemoteScan(scan *LogicalScan) (*PhysicalRemoteScan, error) {
	cols := scan.EffectiveColumns()
	quotedCols := make([]string, len(cols))
	for i, c := range cols {
		quotedCols[i] = QuoteIdent(c.Name)
	}

	var args []any
	sql := fmt.Sprintf("SELECT %s FROM %s.%s",
		strings.Join(quotedCols, ", "),
		QuoteIdent(scan.Table.Meta.Schema),
		QuoteIdent(scan.Table.Meta.Name),
	)

	if scan.RemoteFilter != nil {
		whereSQL, whereArgs, err := RenderRemoteExpr(scan.RemoteFilter, &args)
		if err != nil {
			return nil, err
		}
		sql += " WHERE " + whereSQL
		args = whereArgs
	}

	if scan.RemoteLimit != nil {
		sql += fmt.Sprintf(" LIMIT %d", *scan.RemoteLimit)
	}

	return &PhysicalRemoteScan{
		DatabaseAlias: scan.Table.Meta.DatabaseAlias,
		SchemaName:    scan.Table.Meta.Schema,
		TableName:     scan.Table.Meta.Name,
		TableAlias:    scan.Table.Alias,
		Columns:       cols,
		RemoteSQL:     sql,
		RemoteArgs:    args,
		EstimatedRows: scan.Table.Meta.EstimatedRows,
	}, nil
}

// QuoteIdent safely quotes a PostgreSQL identifier.
func QuoteIdent(ident string) string {
	return `"` + strings.ReplaceAll(ident, `"`, `""`) + `"`
}

// RenderRemoteExpr renders an expression into parameterized PostgreSQL SQL ($1, $2, ...).
func RenderRemoteExpr(expr parser.Expr, args *[]any) (string, []any, error) {
	switch e := expr.(type) {
	case parser.ColumnRef:
		return QuoteIdent(e.Column), *args, nil

	case parser.Literal:
		if e.Kind == parser.LiteralNull {
			return "NULL", *args, nil
		}
		*args = append(*args, e.Value)
		return fmt.Sprintf("$%d", len(*args)), *args, nil

	case parser.UnaryExpr:
		inner, _, err := RenderRemoteExpr(e.Expr, args)
		if err != nil {
			return "", nil, err
		}
		switch e.Op {
		case "IS NULL", "IS NOT NULL":
			return fmt.Sprintf("(%s %s)", inner, e.Op), *args, nil
		default:
			return fmt.Sprintf("(%s %s)", e.Op, inner), *args, nil
		}

	case parser.BinaryExpr:
		left, _, err := RenderRemoteExpr(e.Left, args)
		if err != nil {
			return "", nil, err
		}
		right, _, err := RenderRemoteExpr(e.Right, args)
		if err != nil {
			return "", nil, err
		}
		op := e.Op
		if op == "!=" {
			op = "<>"
		}
		return fmt.Sprintf("(%s %s %s)", left, op, right), *args, nil

	case parser.InExpr:
		left, _, err := RenderRemoteExpr(e.Expr, args)
		if err != nil {
			return "", nil, err
		}
		placeholders := make([]string, len(e.List))
		for i, item := range e.List {
			s, _, err := RenderRemoteExpr(item, args)
			if err != nil {
				return "", nil, err
			}
			placeholders[i] = s
		}
		op := "IN"
		if e.Not {
			op = "NOT IN"
		}
		return fmt.Sprintf("(%s %s (%s))", left, op, strings.Join(placeholders, ", ")), *args, nil

	default:
		return "", nil, fmt.Errorf("cannot render expression %T for remote SQL", expr)
	}
}

func extractEquiJoinKeys(cond parser.Expr, leftSchema, rightSchema []ColumnSchema) (parser.ColumnRef, parser.ColumnRef, parser.Expr, bool) {
	conjuncts := SplitConjuncts(cond)
	for i, c := range conjuncts {
		be, ok := c.(parser.BinaryExpr)
		if !ok || be.Op != "=" {
			continue
		}
		lRef, ok1 := be.Left.(parser.ColumnRef)
		rRef, ok2 := be.Right.(parser.ColumnRef)
		if !ok1 || !ok2 {
			continue
		}

		if inSchema(lRef, leftSchema) && inSchema(rRef, rightSchema) {
			return lRef, rRef, JoinConjuncts(removeIndex(conjuncts, i)), true
		}
		if inSchema(rRef, leftSchema) && inSchema(lRef, rightSchema) {
			return rRef, lRef, JoinConjuncts(removeIndex(conjuncts, i)), true
		}
	}
	return parser.ColumnRef{}, parser.ColumnRef{}, nil, false
}

func inSchema(ref parser.ColumnRef, schema []ColumnSchema) bool {
	for _, col := range schema {
		if ref.Table != "" {
			if strings.EqualFold(col.TableAlias, ref.Table) && strings.EqualFold(col.ColumnName, ref.Column) {
				return true
			}
		} else if strings.EqualFold(col.ColumnName, ref.Column) {
			return true
		}
	}
	return false
}

// SplitConjuncts splits an AND-chained expression into flat conjuncts.
func SplitConjuncts(expr parser.Expr) []parser.Expr {
	if expr == nil {
		return nil
	}
	if be, ok := expr.(parser.BinaryExpr); ok && be.Op == "AND" {
		return append(SplitConjuncts(be.Left), SplitConjuncts(be.Right)...)
	}
	return []parser.Expr{expr}
}

// JoinConjuncts combines a slice of expressions with AND (or returns nil if empty).
func JoinConjuncts(exprs []parser.Expr) parser.Expr {
	if len(exprs) == 0 {
		return nil
	}
	acc := exprs[0]
	for _, e := range exprs[1:] {
		acc = parser.BinaryExpr{Op: "AND", Left: acc, Right: e}
	}
	return acc
}

func removeIndex(in []parser.Expr, idx int) []parser.Expr {
	out := make([]parser.Expr, 0, len(in)-1)
	out = append(out, in[:idx]...)
	out = append(out, in[idx+1:]...)
	return out
}
