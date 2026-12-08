package parser

import (
	"fmt"
	"strconv"
	"strings"

	pg_query "github.com/pganalyze/pg_query_go/v6"
	"github.com/surajvsk/pg-crossdb/internal/result"
)

func extractSelect(sel *pg_query.SelectStmt, explain bool) (*SelectStatement, error) {
	if sel == nil {
		return nil, result.SyntaxError("empty SELECT statement")
	}
	if sel.IntoClause != nil {
		return nil, result.FeatureNotSupported("SELECT INTO is not supported in read-only mode")
	}
	if len(sel.LockingClause) > 0 {
		return nil, result.FeatureNotSupported("locking clauses (FOR UPDATE / FOR SHARE) are not supported in read-only mode")
	}
	if sel.WithClause != nil {
		return nil, result.FeatureNotSupported("Common Table Expressions (WITH) are not yet supported (planned for Phase 6)")
	}
	if sel.Op != pg_query.SetOperation_SETOP_NONE && sel.Op != pg_query.SetOperation_SET_OPERATION_UNDEFINED {
		return nil, result.FeatureNotSupported("set operations (UNION / INTERSECT / EXCEPT) are not yet supported")
	}
	if len(sel.FromClause) == 0 {
		return nil, result.FeatureNotSupported("SELECT without FROM clause is not supported by the distributed query engine")
	}
	if len(sel.FromClause) > 1 {
		return nil, result.FeatureNotSupported("implicit comma joins in FROM are not supported; use explicit INNER JOIN or LEFT JOIN")
	}

	stmt := &SelectStatement{
		Explain:  explain,
		Distinct: len(sel.DistinctClause) > 0,
	}

	// 1. Target list
	if len(sel.TargetList) == 0 {
		return nil, result.SyntaxError("SELECT statement must specify at least one target expression")
	}
	for _, node := range sel.TargetList {
		rt := node.GetResTarget()
		if rt == nil {
			return nil, result.SyntaxError("unexpected node in SELECT target list")
		}
		target, err := extractSelectTarget(rt)
		if err != nil {
			return nil, err
		}
		stmt.Targets = append(stmt.Targets, target)
	}

	// 2. FROM & JOIN tree
	baseTable, joins, err := extractFromNode(sel.FromClause[0])
	if err != nil {
		return nil, err
	}
	stmt.From = baseTable
	stmt.Joins = joins

	// 3. WHERE
	if sel.WhereClause != nil {
		whereExpr, err := extractExpr(sel.WhereClause)
		if err != nil {
			return nil, err
		}
		stmt.Where = whereExpr
	}

	// 3b. GROUP BY & HAVING
	for _, gNode := range sel.GroupClause {
		gExpr, err := extractExpr(gNode)
		if err != nil {
			return nil, err
		}
		stmt.GroupBy = append(stmt.GroupBy, gExpr)
	}
	if sel.HavingClause != nil {
		havingExpr, err := extractExpr(sel.HavingClause)
		if err != nil {
			return nil, err
		}
		stmt.Having = havingExpr
	}

	// 4. ORDER BY
	for _, node := range sel.SortClause {
		sb := node.GetSortBy()
		if sb == nil {
			return nil, result.SyntaxError("unexpected node in ORDER BY clause")
		}
		expr, err := extractExpr(sb.Node)
		if err != nil {
			return nil, err
		}
		item := OrderByItem{
			Expr: expr,
			Desc: sb.SortbyDir == pg_query.SortByDir_SORTBY_DESC,
		}
		switch sb.SortbyNulls {
		case pg_query.SortByNulls_SORTBY_NULLS_FIRST:
			v := true
			item.NullsFirst = &v
		case pg_query.SortByNulls_SORTBY_NULLS_LAST:
			v := false
			item.NullsFirst = &v
		}
		stmt.OrderBy = append(stmt.OrderBy, item)
	}

	// 5. LIMIT & OFFSET
	if sel.LimitCount != nil {
		n, err := extractIntLiteral(sel.LimitCount, "LIMIT")
		if err != nil {
			return nil, err
		}
		if n < 0 {
			return nil, result.SyntaxError("LIMIT must not be negative")
		}
		stmt.Limit = &n
	}
	if sel.LimitOffset != nil {
		n, err := extractIntLiteral(sel.LimitOffset, "OFFSET")
		if err != nil {
			return nil, err
		}
		if n < 0 {
			return nil, result.SyntaxError("OFFSET must not be negative")
		}
		stmt.Offset = &n
	}

	return stmt, nil
}

func extractSelectTarget(rt *pg_query.ResTarget) (SelectTarget, error) {
	if cr := rt.Val.GetColumnRef(); cr != nil {
		// Handle `*` and `alias.*`
		if len(cr.Fields) == 1 && cr.Fields[0].GetAStar() != nil {
			return SelectTarget{Star: true}, nil
		}
		if len(cr.Fields) == 2 && cr.Fields[1].GetAStar() != nil {
			if s := cr.Fields[0].GetString_(); s != nil {
				return SelectTarget{Star: true, StarTable: s.Sval}, nil
			}
		}
	}

	expr, err := extractExpr(rt.Val)
	if err != nil {
		return SelectTarget{}, err
	}
	return SelectTarget{
		Expr:  expr,
		Alias: rt.Name,
	}, nil
}

func extractFromNode(node *pg_query.Node) (TableRef, []JoinClause, error) {
	if rv := node.GetRangeVar(); rv != nil {
		return extractRangeVar(rv), nil, nil
	}

	if je := node.GetJoinExpr(); je != nil {
		if je.IsNatural {
			return TableRef{}, nil, result.FeatureNotSupported("NATURAL JOIN is not supported")
		}
		if len(je.UsingClause) > 0 {
			return TableRef{}, nil, result.FeatureNotSupported("JOIN ... USING is not supported; use ON")
		}

		var joinType JoinType
		switch je.Jointype {
		case pg_query.JoinType_JOIN_INNER:
			if je.Quals == nil {
				return TableRef{}, nil, result.FeatureNotSupported("CROSS JOIN is not yet supported")
			}
			joinType = JoinInner
		case pg_query.JoinType_JOIN_LEFT:
			joinType = JoinLeft
		default:
			return TableRef{}, nil, result.FeatureNotSupported(fmt.Sprintf("join type %s is not yet supported (supported: INNER JOIN, LEFT JOIN)", je.Jointype.String()))
		}

		baseTable, leftJoins, err := extractFromNode(je.Larg)
		if err != nil {
			return TableRef{}, nil, err
		}

		rightRV := je.Rarg.GetRangeVar()
		if rightRV == nil {
			return TableRef{}, nil, result.FeatureNotSupported("nested subqueries or parenthesized right-hand joins are not yet supported")
		}

		cond, err := extractExpr(je.Quals)
		if err != nil {
			return TableRef{}, nil, err
		}

		joins := append(leftJoins, JoinClause{
			Type:      joinType,
			Table:     extractRangeVar(rightRV),
			Condition: cond,
		})
		return baseTable, joins, nil
	}

	return TableRef{}, nil, result.FeatureNotSupported("unsupported FROM clause source (subqueries/functions are not yet supported)")
}

func extractRangeVar(rv *pg_query.RangeVar) TableRef {
	ref := TableRef{
		Table: rv.Relname,
	}
	if rv.Alias != nil {
		ref.Alias = rv.Alias.Aliasname
	}

	switch {
	case rv.Catalogname != "":
		// 3-part: database_alias.schema.table
		ref.Database = rv.Catalogname
		ref.Schema = rv.Schemaname
		ref.Parts = 3
	case rv.Schemaname != "":
		// 2-part: database_alias.table (PG CrossDB convention)
		ref.Database = rv.Schemaname
		ref.Parts = 2
	default:
		ref.Parts = 1
	}

	return ref
}

func extractExpr(node *pg_query.Node) (Expr, error) {
	if node == nil {
		return nil, result.SyntaxError("unexpected nil expression")
	}

	switch n := node.Node.(type) {
	case *pg_query.Node_ColumnRef:
		return extractColumnRef(n.ColumnRef)

	case *pg_query.Node_AConst:
		return extractConst(n.AConst)

	case *pg_query.Node_AExpr:
		return extractAExpr(n.AExpr)

	case *pg_query.Node_BoolExpr:
		return extractBoolExpr(n.BoolExpr)

	case *pg_query.Node_NullTest:
		inner, err := extractExpr(n.NullTest.Arg)
		if err != nil {
			return nil, err
		}
		op := "IS NULL"
		if n.NullTest.Nulltesttype == pg_query.NullTestType_IS_NOT_NULL {
			op = "IS NOT NULL"
		}
		return UnaryExpr{Op: op, Expr: inner}, nil

	case *pg_query.Node_TypeCast:
		// Allow simple literal casts like '100'::numeric or true::bool by unwrapping or evaluating.
		return extractExpr(n.TypeCast.Arg)

	case *pg_query.Node_FuncCall:
		return extractFuncCall(n.FuncCall)

	default:
		return nil, result.FeatureNotSupported(fmt.Sprintf("unsupported SQL expression %T", node.Node))
	}
}

func extractFuncCall(fc *pg_query.FuncCall) (Expr, error) {
	if len(fc.Funcname) == 0 {
		return nil, result.SyntaxError("empty function name")
	}
	last := fc.Funcname[len(fc.Funcname)-1].GetString_()
	if last == nil {
		return nil, result.SyntaxError("invalid function name")
	}
	name := strings.ToUpper(last.Sval)
	switch name {
	case "COUNT", "SUM", "AVG", "MIN", "MAX":
	default:
		return nil, result.FeatureNotSupported(fmt.Sprintf("function %s() is not yet supported (supported aggregates: COUNT, SUM, AVG, MIN, MAX)", name))
	}

	if fc.AggStar {
		if name != "COUNT" {
			return nil, result.SyntaxError(fmt.Sprintf("%s(*) is not valid; only COUNT(*) is supported", name))
		}
		return FuncCallExpr{Name: name, Star: true, Distinct: fc.AggDistinct}, nil
	}

	args := make([]Expr, 0, len(fc.Args))
	for _, a := range fc.Args {
		e, err := extractExpr(a)
		if err != nil {
			return nil, err
		}
		args = append(args, e)
	}
	if len(args) != 1 {
		return nil, result.SyntaxError(fmt.Sprintf("%s() requires exactly 1 argument, got %d", name, len(args)))
	}
	return FuncCallExpr{
		Name:     name,
		Args:     args,
		Distinct: fc.AggDistinct,
	}, nil
}

func extractColumnRef(cr *pg_query.ColumnRef) (Expr, error) {
	switch len(cr.Fields) {
	case 1:
		s := cr.Fields[0].GetString_()
		if s == nil {
			return nil, result.SyntaxError("invalid column reference")
		}
		return ColumnRef{Column: s.Sval}, nil
	case 2:
		t := cr.Fields[0].GetString_()
		c := cr.Fields[1].GetString_()
		if t == nil || c == nil {
			return nil, result.SyntaxError("invalid qualified column reference")
		}
		return ColumnRef{Table: t.Sval, Column: c.Sval}, nil
	default:
		return nil, result.SyntaxError("column reference must be 'column' or 'table.column'")
	}
}

func extractConst(c *pg_query.A_Const) (Expr, error) {
	if c.Isnull {
		return Literal{Kind: LiteralNull, Value: nil}, nil
	}
	switch v := c.Val.(type) {
	case *pg_query.A_Const_Ival:
		return Literal{Kind: LiteralInt, Value: int64(v.Ival.Ival)}, nil
	case *pg_query.A_Const_Fval:
		f, err := strconv.ParseFloat(v.Fval.Fval, 64)
		if err != nil {
			return nil, result.SyntaxError(fmt.Sprintf("invalid numeric literal %q", v.Fval.Fval))
		}
		return Literal{Kind: LiteralFloat, Value: f}, nil
	case *pg_query.A_Const_Sval:
		return Literal{Kind: LiteralString, Value: v.Sval.Sval}, nil
	case *pg_query.A_Const_Boolval:
		return Literal{Kind: LiteralBool, Value: v.Boolval.Boolval}, nil
	default:
		return nil, result.FeatureNotSupported(fmt.Sprintf("unsupported constant literal %T", c.Val))
	}
}

func extractAExpr(ae *pg_query.A_Expr) (Expr, error) {
	op := ""
	if len(ae.Name) > 0 {
		if s := ae.Name[len(ae.Name)-1].GetString_(); s != nil {
			op = s.Sval
		}
	}

	switch ae.Kind {
	case pg_query.A_Expr_Kind_AEXPR_OP:
		// Unary prefix operator (e.g., -5)
		if ae.Lexpr == nil && ae.Rexpr != nil {
			right, err := extractExpr(ae.Rexpr)
			if err != nil {
				return nil, err
			}
			return UnaryExpr{Op: op, Expr: right}, nil
		}

		left, err := extractExpr(ae.Lexpr)
		if err != nil {
			return nil, err
		}
		right, err := extractExpr(ae.Rexpr)
		if err != nil {
			return nil, err
		}
		normOp, err := normalizeBinaryOp(op)
		if err != nil {
			return nil, err
		}
		return BinaryExpr{Op: normOp, Left: left, Right: right}, nil

	case pg_query.A_Expr_Kind_AEXPR_LIKE:
		left, err := extractExpr(ae.Lexpr)
		if err != nil {
			return nil, err
		}
		right, err := extractExpr(ae.Rexpr)
		if err != nil {
			return nil, err
		}
		if op == "!~~" {
			return UnaryExpr{Op: "NOT", Expr: BinaryExpr{Op: "LIKE", Left: left, Right: right}}, nil
		}
		return BinaryExpr{Op: "LIKE", Left: left, Right: right}, nil

	case pg_query.A_Expr_Kind_AEXPR_ILIKE:
		left, err := extractExpr(ae.Lexpr)
		if err != nil {
			return nil, err
		}
		right, err := extractExpr(ae.Rexpr)
		if err != nil {
			return nil, err
		}
		if op == "!~~*" {
			return UnaryExpr{Op: "NOT", Expr: BinaryExpr{Op: "ILIKE", Left: left, Right: right}}, nil
		}
		return BinaryExpr{Op: "ILIKE", Left: left, Right: right}, nil

	case pg_query.A_Expr_Kind_AEXPR_IN:
		left, err := extractExpr(ae.Lexpr)
		if err != nil {
			return nil, err
		}
		listNode := ae.Rexpr.GetList()
		if listNode == nil {
			return nil, result.FeatureNotSupported("IN subqueries are not yet supported; use IN (val1, val2, ...)")
		}
		items := make([]Expr, 0, len(listNode.Items))
		for _, item := range listNode.Items {
			e, err := extractExpr(item)
			if err != nil {
				return nil, err
			}
			items = append(items, e)
		}
		return InExpr{Expr: left, List: items, Not: op == "<>"}, nil

	case pg_query.A_Expr_Kind_AEXPR_BETWEEN, pg_query.A_Expr_Kind_AEXPR_NOT_BETWEEN:
		left, err := extractExpr(ae.Lexpr)
		if err != nil {
			return nil, err
		}
		listNode := ae.Rexpr.GetList()
		if listNode == nil || len(listNode.Items) != 2 {
			return nil, result.SyntaxError("invalid BETWEEN expression")
		}
		low, err := extractExpr(listNode.Items[0])
		if err != nil {
			return nil, err
		}
		high, err := extractExpr(listNode.Items[1])
		if err != nil {
			return nil, err
		}
		between := BinaryExpr{
			Op:    "AND",
			Left:  BinaryExpr{Op: ">=", Left: left, Right: low},
			Right: BinaryExpr{Op: "<=", Left: left, Right: high},
		}
		if ae.Kind == pg_query.A_Expr_Kind_AEXPR_NOT_BETWEEN {
			return UnaryExpr{Op: "NOT", Expr: between}, nil
		}
		return between, nil

	default:
		return nil, result.FeatureNotSupported(fmt.Sprintf("unsupported operator expression kind %s", ae.Kind.String()))
	}
}

func extractBoolExpr(be *pg_query.BoolExpr) (Expr, error) {
	switch be.Boolop {
	case pg_query.BoolExprType_NOT_EXPR:
		if len(be.Args) != 1 {
			return nil, result.SyntaxError("NOT requires a single operand")
		}
		inner, err := extractExpr(be.Args[0])
		if err != nil {
			return nil, err
		}
		return UnaryExpr{Op: "NOT", Expr: inner}, nil

	case pg_query.BoolExprType_AND_EXPR, pg_query.BoolExprType_OR_EXPR:
		op := "AND"
		if be.Boolop == pg_query.BoolExprType_OR_EXPR {
			op = "OR"
		}
		if len(be.Args) < 2 {
			return nil, result.SyntaxError(op + " requires at least two operands")
		}
		acc, err := extractExpr(be.Args[0])
		if err != nil {
			return nil, err
		}
		for _, arg := range be.Args[1:] {
			right, err := extractExpr(arg)
			if err != nil {
				return nil, err
			}
			acc = BinaryExpr{Op: op, Left: acc, Right: right}
		}
		return acc, nil

	default:
		return nil, result.FeatureNotSupported("unsupported boolean expression")
	}
}

func normalizeBinaryOp(op string) (string, error) {
	switch strings.ToUpper(op) {
	case "=", "<", "<=", ">", ">=":
		return op, nil
	case "<>", "!=":
		return "!=", nil
	default:
		return "", result.FeatureNotSupported(fmt.Sprintf("operator %q is not supported", op))
	}
}

func extractIntLiteral(node *pg_query.Node, clause string) (int64, error) {
	c := node.GetAConst()
	if c == nil {
		return 0, result.FeatureNotSupported(clause + " must be an integer constant")
	}
	iv, ok := c.Val.(*pg_query.A_Const_Ival)
	if !ok {
		return 0, result.SyntaxError(clause + " must be an integer constant")
	}
	return int64(iv.Ival.Ival), nil
}
