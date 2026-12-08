package executor

import (
	"fmt"
	"math/big"
	"regexp"
	"strings"
	"time"

	"github.com/jackc/pgx/v5/pgtype"
	"github.com/surajvsk/pg-crossdb/internal/parser"
	"github.com/surajvsk/pg-crossdb/internal/planner"
)

// FindColumnIndex locates ref in schema (table+column match, or unqualified column match).
func FindColumnIndex(ref parser.ColumnRef, schema []planner.ColumnSchema) (int, error) {
	for i, col := range schema {
		if ref.Table != "" {
			if strings.EqualFold(col.TableAlias, ref.Table) && strings.EqualFold(col.ColumnName, ref.Column) {
				return i, nil
			}
		} else {
			if strings.EqualFold(col.ColumnName, ref.Column) || strings.EqualFold(col.OutputName, ref.Column) {
				return i, nil
			}
		}
	}
	return -1, fmt.Errorf("column %q not found in operator schema", ref.String())
}

// EvalExpr evaluates an expression against a row, returning nil for SQL NULL.
func EvalExpr(expr parser.Expr, row Row, schema []planner.ColumnSchema) (any, error) {
	switch e := expr.(type) {
	case parser.ColumnRef:
		idx, err := FindColumnIndex(e, schema)
		if err != nil {
			return nil, err
		}
		if idx >= len(row) {
			return nil, nil
		}
		return unwrapNull(row[idx]), nil

	case parser.Literal:
		if e.Kind == parser.LiteralNull {
			return nil, nil
		}
		return e.Value, nil

	case parser.UnaryExpr:
		val, err := EvalExpr(e.Expr, row, schema)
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
				return nil, fmt.Errorf("NOT requires boolean operand, got %T", val)
			}
			return !b, nil
		case "-":
			if val == nil {
				return nil, nil
			}
			if r, ok := toBigRat(val); ok {
				f, _ := new(big.Rat).Neg(r).Float64()
				return f, nil
			}
			return nil, fmt.Errorf("unary minus requires numeric operand, got %T", val)
		default:
			return nil, fmt.Errorf("unsupported unary operator %q", e.Op)
		}

	case parser.BinaryExpr:
		switch e.Op {
		case "AND":
			return evalAnd(e.Left, e.Right, row, schema)
		case "OR":
			return evalOr(e.Left, e.Right, row, schema)
		}

		left, err := EvalExpr(e.Left, row, schema)
		if err != nil {
			return nil, err
		}
		right, err := EvalExpr(e.Right, row, schema)
		if err != nil {
			return nil, err
		}
		if left == nil || right == nil {
			return nil, nil // SQL NULL propagation
		}

		switch e.Op {
		case "=", "!=", "<", "<=", ">", ">=":
			cmp, err := CompareValues(left, right)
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
			}

		case "LIKE", "ILIKE":
			ls, ok1 := toString(left)
			rs, ok2 := toString(right)
			if !ok1 || !ok2 {
				return nil, fmt.Errorf("%s requires string operands", e.Op)
			}
			return matchLike(ls, rs, e.Op == "ILIKE"), nil
		}

		return nil, fmt.Errorf("unsupported binary operator %q", e.Op)

	case parser.InExpr:
		left, err := EvalExpr(e.Expr, row, schema)
		if err != nil {
			return nil, err
		}
		if left == nil {
			return nil, nil
		}
		sawNull := false
		for _, item := range e.List {
			rv, err := EvalExpr(item, row, schema)
			if err != nil {
				return nil, err
			}
			if rv == nil {
				sawNull = true
				continue
			}
			cmp, err := CompareValues(left, rv)
			if err != nil {
				return nil, err
			}
			if cmp == 0 {
				return !e.Not, nil
			}
		}
		if sawNull {
			return nil, nil
		}
		return e.Not, nil

	default:
		return nil, fmt.Errorf("unsupported expression %T", expr)
	}
}

// EvalPredicate evaluates a boolean predicate; SQL NULL evaluates to false for row filtering.
func EvalPredicate(expr parser.Expr, row Row, schema []planner.ColumnSchema) (bool, error) {
	if expr == nil {
		return true, nil
	}
	v, err := EvalExpr(expr, row, schema)
	if err != nil {
		return false, err
	}
	if v == nil {
		return false, nil
	}
	b, ok := v.(bool)
	if !ok {
		return false, fmt.Errorf("predicate did not evaluate to boolean (got %T)", v)
	}
	return b, nil
}

func evalAnd(lExpr, rExpr parser.Expr, row Row, schema []planner.ColumnSchema) (any, error) {
	lv, err := EvalExpr(lExpr, row, schema)
	if err != nil {
		return nil, err
	}
	if b, ok := lv.(bool); ok && !b {
		return false, nil // FALSE AND NULL -> FALSE
	}
	rv, err := EvalExpr(rExpr, row, schema)
	if err != nil {
		return nil, err
	}
	if b, ok := rv.(bool); ok && !b {
		return false, nil // NULL AND FALSE -> FALSE
	}
	if lv == nil || rv == nil {
		return nil, nil
	}
	return true, nil
}

func evalOr(lExpr, rExpr parser.Expr, row Row, schema []planner.ColumnSchema) (any, error) {
	lv, err := EvalExpr(lExpr, row, schema)
	if err != nil {
		return nil, err
	}
	if b, ok := lv.(bool); ok && b {
		return true, nil // TRUE OR NULL -> TRUE
	}
	rv, err := EvalExpr(rExpr, row, schema)
	if err != nil {
		return nil, err
	}
	if b, ok := rv.(bool); ok && b {
		return true, nil // NULL OR TRUE -> TRUE
	}
	if lv == nil || rv == nil {
		return nil, nil
	}
	return false, nil
}

// CompareValues compares two non-nil SQL values, returning -1, 0, or +1.
func CompareValues(a, b any) (int, error) {
	a = unwrapNull(a)
	b = unwrapNull(b)

	// Numeric comparison (int*, uint*, float*, pgtype.Numeric) using exact big.Rat
	if ra, okA := toBigRat(a); okA {
		if rb, okB := toBigRat(b); okB {
			return ra.Cmp(rb), nil
		}
	}

	// Bool comparison
	if ba, okA := a.(bool); okA {
		if bb, okB := b.(bool); okB {
			if ba == bb {
				return 0, nil
			}
			if !ba && bb {
				return -1, nil
			}
			return 1, nil
		}
	}

	// Timestamp comparison
	if ta, okA := a.(time.Time); okA {
		if tb, okB := b.(time.Time); okB {
			if ta.Before(tb) {
				return -1, nil
			}
			if ta.After(tb) {
				return 1, nil
			}
			return 0, nil
		}
	}

	// String comparison
	if sa, okA := toString(a); okA {
		if sb, okB := toString(b); okB {
			return strings.Compare(sa, sb), nil
		}
	}

	return 0, fmt.Errorf("cannot compare values of types %T and %T", a, b)
}

// NormalizeJoinKey converts a join key value to a canonical comparable string key
// so compatible types (e.g. int32(1), int64(1), Numeric(1.00)) hash identically.
// Returns ("", false) for SQL NULL (since NULL never matches in equality joins).
func NormalizeJoinKey(v any) (string, bool) {
	v = unwrapNull(v)
	if v == nil {
		return "", false
	}
	if r, ok := toBigRat(v); ok {
		return "N:" + r.RatString(), true
	}
	if b, ok := v.(bool); ok {
		if b {
			return "B:1", true
		}
		return "B:0", true
	}
	if t, ok := v.(time.Time); ok {
		return "T:" + t.UTC().Format(time.RFC3339Nano), true
	}
	if s, ok := toString(v); ok {
		return "S:" + s, true
	}
	return fmt.Sprintf("O:%v", v), true
}

func unwrapNull(v any) any {
	switch val := v.(type) {
	case pgtype.Numeric:
		if !val.Valid {
			return nil
		}
		return val
	case *pgtype.Numeric:
		if val == nil || !val.Valid {
			return nil
		}
		return *val
	default:
		return v
	}
}

func toBigRat(v any) (*big.Rat, bool) {
	switch val := v.(type) {
	case int:
		return new(big.Rat).SetInt64(int64(val)), true
	case int8:
		return new(big.Rat).SetInt64(int64(val)), true
	case int16:
		return new(big.Rat).SetInt64(int64(val)), true
	case int32:
		return new(big.Rat).SetInt64(int64(val)), true
	case int64:
		return new(big.Rat).SetInt64(val), true
	case uint:
		return new(big.Rat).SetUint64(uint64(val)), true
	case uint8:
		return new(big.Rat).SetUint64(uint64(val)), true
	case uint16:
		return new(big.Rat).SetUint64(uint64(val)), true
	case uint32:
		return new(big.Rat).SetUint64(uint64(val)), true
	case uint64:
		return new(big.Rat).SetUint64(val), true
	case float32:
		r := new(big.Rat).SetFloat64(float64(val))
		return r, r != nil
	case float64:
		r := new(big.Rat).SetFloat64(val)
		return r, r != nil
	case pgtype.Numeric:
		if !val.Valid || val.Int == nil {
			return nil, false
		}
		return numericToRat(val.Int, val.Exp), true
	case *pgtype.Numeric:
		if val == nil || !val.Valid || val.Int == nil {
			return nil, false
		}
		return numericToRat(val.Int, val.Exp), true
	case *big.Rat:
		if val == nil {
			return nil, false
		}
		return val, true
	default:
		return nil, false
	}
}

func numericToRat(mantissa *big.Int, exp int32) *big.Rat {
	r := new(big.Rat).SetInt(mantissa)
	if exp == 0 {
		return r
	}
	ten := big.NewInt(10)
	if exp > 0 {
		pow := new(big.Int).Exp(ten, big.NewInt(int64(exp)), nil)
		return r.Mul(r, new(big.Rat).SetInt(pow))
	}
	pow := new(big.Int).Exp(ten, big.NewInt(int64(-exp)), nil)
	return r.Quo(r, new(big.Rat).SetInt(pow))
}

func toString(v any) (string, bool) {
	switch val := v.(type) {
	case string:
		return val, true
	case []byte:
		return string(val), true
	default:
		return "", false
	}
}

func matchLike(s, pattern string, caseInsensitive bool) bool {
	if caseInsensitive {
		s = strings.ToLower(s)
		pattern = strings.ToLower(pattern)
	}
	var b strings.Builder
	b.WriteString("^")
	for _, r := range pattern {
		switch r {
		case '%':
			b.WriteString(".*")
		case '_':
			b.WriteString(".")
		default:
			b.WriteString(regexp.QuoteMeta(string(r)))
		}
	}
	b.WriteString("$")
	re, err := regexp.Compile("(?s)" + b.String())
	if err != nil {
		return false
	}
	return re.MatchString(s)
}
