package validator

import (
	"fmt"
	"strings"

	"github.com/surajvsk/pg-crossdb/internal/catalog"
	"github.com/surajvsk/pg-crossdb/internal/parser"
	"github.com/surajvsk/pg-crossdb/internal/result"
)

// BoundColumn represents a validated output column in the SELECT list.
type BoundColumn struct {
	OutputName string
	TableAlias string
	Column     catalog.ColumnMeta
	Expr       parser.Expr
}

type typeFamily int

const (
	familyUnknown typeFamily = iota
	familyNumeric
	familyText
	familyBool
	familyTemporal
	familyUUID
	familyNull
)

func oidFamily(oid uint32) typeFamily {
	switch oid {
	case result.OIDInt2, result.OIDInt4, result.OIDInt8, result.OIDFloat4, result.OIDFloat8, result.OIDNumeric:
		return familyNumeric
	case result.OIDText, result.OIDVarchar, 1042: // 1042 = bpchar/char
		return familyText
	case result.OIDBool:
		return familyBool
	case result.OIDDate, result.OIDTimestamp, result.OIDTimestamptz:
		return familyTemporal
	case result.OIDUUID:
		return familyUUID
	default:
		return familyUnknown
	}
}

func literalFamily(kind parser.LiteralKind) typeFamily {
	switch kind {
	case parser.LiteralNull:
		return familyNull
	case parser.LiteralInt, parser.LiteralFloat:
		return familyNumeric
	case parser.LiteralString:
		return familyText
	case parser.LiteralBool:
		return familyBool
	default:
		return familyUnknown
	}
}

func familiesCompatible(a, b typeFamily) bool {
	if a == familyUnknown || b == familyUnknown || a == familyNull || b == familyNull {
		return true
	}
	if a == b {
		return true
	}
	// PostgreSQL allows comparing string literals (e.g. '2026-01-01', UUID strings) with temporal/UUID columns.
	if (a == familyText && (b == familyTemporal || b == familyUUID)) ||
		(b == familyText && (a == familyTemporal || a == familyUUID)) {
		return true
	}
	return false
}

func resolveColumnRef(scope *tableScope, ref parser.ColumnRef) (*BoundTable, catalog.ColumnMeta, error) {
	if ref.Table != "" {
		bt, ok := scope.get(ref.Table)
		if !ok {
			return nil, catalog.ColumnMeta{}, result.NewError("42P01",
				fmt.Sprintf("missing FROM-clause entry for table %q", ref.Table),
			)
		}
		col, ok := bt.Meta.FindColumn(ref.Column)
		if !ok {
			return nil, catalog.ColumnMeta{}, result.NewError("42703",
				fmt.Sprintf("column %s.%s does not exist", ref.Table, ref.Column),
			)
		}
		return bt, col, nil
	}

	var matchedTable *BoundTable
	var matchedCol catalog.ColumnMeta
	matches := 0

	for _, bt := range scope.order {
		if col, ok := bt.Meta.FindColumn(ref.Column); ok {
			matchedTable = bt
			matchedCol = col
			matches++
		}
	}

	switch matches {
	case 0:
		return nil, catalog.ColumnMeta{}, result.NewError("42703",
			fmt.Sprintf("column %q does not exist", ref.Column),
		)
	case 1:
		return matchedTable, matchedCol, nil
	default:
		return nil, catalog.ColumnMeta{}, result.NewError("42702",
			fmt.Sprintf("column reference %q is ambiguous", ref.Column),
		)
	}
}

func validateExpr(scope *tableScope, expr parser.Expr, outputAliases map[string]BoundColumn) (typeFamily, error) {
	switch e := expr.(type) {
	case parser.ColumnRef:
		if e.Table == "" && outputAliases != nil {
			if bc, ok := outputAliases[strings.ToLower(e.Column)]; ok {
				return oidFamily(bc.Column.TypeOID), nil
			}
		}
		_, col, err := resolveColumnRef(scope, e)
		if err != nil {
			return familyUnknown, err
		}
		return oidFamily(col.TypeOID), nil

	case parser.Literal:
		return literalFamily(e.Kind), nil

	case parser.UnaryExpr:
		innerFam, err := validateExpr(scope, e.Expr, outputAliases)
		if err != nil {
			return familyUnknown, err
		}
		switch e.Op {
		case "IS NULL", "IS NOT NULL", "NOT":
			return familyBool, nil
		default:
			return innerFam, nil
		}

	case parser.BinaryExpr:
		leftFam, err := validateExpr(scope, e.Left, outputAliases)
		if err != nil {
			return familyUnknown, err
		}
		rightFam, err := validateExpr(scope, e.Right, outputAliases)
		if err != nil {
			return familyUnknown, err
		}

		switch e.Op {
		case "AND", "OR":
			return familyBool, nil
		case "=", "!=", "<", "<=", ">", ">=":
			if !familiesCompatible(leftFam, rightFam) {
				return familyUnknown, result.NewError("42883",
					fmt.Sprintf("incompatible data types in comparison: %s %s %s", e.Left.String(), e.Op, e.Right.String()),
				)
			}
			return familyBool, nil
		case "LIKE", "ILIKE":
			if leftFam != familyUnknown && leftFam != familyText && leftFam != familyNull {
				return familyUnknown, result.NewError("42883",
					fmt.Sprintf("%s requires text operand on left side: %s", e.Op, e.Left.String()),
				)
			}
			return familyBool, nil
		default:
			return familyUnknown, result.FeatureNotSupported(fmt.Sprintf("unsupported operator %q", e.Op))
		}

	case parser.InExpr:
		leftFam, err := validateExpr(scope, e.Expr, outputAliases)
		if err != nil {
			return familyUnknown, err
		}
		for _, item := range e.List {
			itemFam, err := validateExpr(scope, item, outputAliases)
			if err != nil {
				return familyUnknown, err
			}
			if !familiesCompatible(leftFam, itemFam) {
				return familyUnknown, result.NewError("42883",
					fmt.Sprintf("incompatible data types in IN list: %s vs %s", e.Expr.String(), item.String()),
				)
			}
		}
		return familyBool, nil

	case parser.FuncCallExpr:
		if e.Star {
			return familyNumeric, nil
		}
		argFam, err := validateExpr(scope, e.Args[0], outputAliases)
		if err != nil {
			return familyUnknown, err
		}
		switch e.Name {
		case "COUNT":
			return familyNumeric, nil
		case "SUM", "AVG":
			if argFam != familyUnknown && argFam != familyNumeric && argFam != familyNull {
				return familyUnknown, result.NewError("42883",
					fmt.Sprintf("%s() requires a numeric operand: %s", e.Name, e.Args[0].String()),
				)
			}
			return familyNumeric, nil
		case "MIN", "MAX":
			return argFam, nil
		default:
			return familyUnknown, result.FeatureNotSupported(fmt.Sprintf("unsupported function %s", e.Name))
		}

	default:
		return familyUnknown, result.FeatureNotSupported(fmt.Sprintf("unsupported expression %T", expr))
	}
}

func inferFuncTypeOID(scope *tableScope, fc parser.FuncCallExpr) uint32 {
	switch fc.Name {
	case "COUNT":
		return result.OIDInt8
	case "SUM", "AVG":
		return result.OIDNumeric
	case "MIN", "MAX":
		if len(fc.Args) == 1 {
			if cr, ok := fc.Args[0].(parser.ColumnRef); ok {
				if _, col, err := resolveColumnRef(scope, cr); err == nil {
					return col.TypeOID
				}
			}
		}
		return result.OIDText
	default:
		return result.OIDText
	}
}

func containsAggregate(expr parser.Expr) bool {
	if expr == nil {
		return false
	}
	switch e := expr.(type) {
	case parser.FuncCallExpr:
		return true
	case parser.UnaryExpr:
		return containsAggregate(e.Expr)
	case parser.BinaryExpr:
		return containsAggregate(e.Left) || containsAggregate(e.Right)
	case parser.InExpr:
		if containsAggregate(e.Expr) {
			return true
		}
		for _, item := range e.List {
			if containsAggregate(item) {
				return true
			}
		}
	}
	return false
}
