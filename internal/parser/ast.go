package parser

import "fmt"

// JoinType identifies supported SQL join types.
type JoinType string

const (
	JoinInner JoinType = "INNER"
	JoinLeft  JoinType = "LEFT"
)

// SelectStatement is PG CrossDB's engine-native representation of a parsed SELECT query.
type SelectStatement struct {
	Explain  bool
	Distinct bool
	Targets  []SelectTarget
	From     TableRef
	Joins    []JoinClause
	Where    Expr
	GroupBy  []Expr
	Having   Expr
	OrderBy  []OrderByItem
	Limit    *int64
	Offset   *int64
}

// SelectTarget represents one item in a SELECT projection list.
type SelectTarget struct {
	Expr      Expr
	Alias     string
	Star      bool
	StarTable string // non-empty for qualified wildcards like u.*
}

// TableRef represents a table reference in FROM or JOIN.
type TableRef struct {
	Database string // database alias (from 2-part db.table or 3-part db.schema.table)
	Schema   string // explicit schema (only populated for 3-part db.schema.table)
	Table    string
	Alias    string
	Parts    int // 1, 2, or 3
}

// EffectiveName returns the alias if provided, otherwise the table name.
func (t TableRef) EffectiveName() string {
	if t.Alias != "" {
		return t.Alias
	}
	return t.Table
}

// JoinClause represents a JOIN with its target table and ON condition.
type JoinClause struct {
	Type      JoinType
	Table     TableRef
	Condition Expr
}

// OrderByItem represents a single ORDER BY expression and direction.
type OrderByItem struct {
	Expr       Expr
	Desc       bool
	NullsFirst *bool
}

// Expr is implemented by all SQL expression AST nodes.
type Expr interface {
	exprNode()
	String() string
}

// ColumnRef references a column, optionally qualified by table/alias name.
type ColumnRef struct {
	Table  string
	Column string
}

func (ColumnRef) exprNode() {}
func (c ColumnRef) String() string {
	if c.Table != "" {
		return c.Table + "." + c.Column
	}
	return c.Column
}

// LiteralKind classifies a constant literal value.
type LiteralKind int

const (
	LiteralNull LiteralKind = iota
	LiteralString
	LiteralInt
	LiteralFloat
	LiteralBool
)

// Literal represents a SQL constant value.
type Literal struct {
	Kind  LiteralKind
	Value any
}

func (Literal) exprNode() {}
func (l Literal) String() string {
	if l.Kind == LiteralNull {
		return "NULL"
	}
	if l.Kind == LiteralString {
		return fmt.Sprintf("'%v'", l.Value)
	}
	return fmt.Sprintf("%v", l.Value)
}

// BinaryExpr represents a binary operation such as =, !=, <, <=, >, >=, AND, OR, LIKE.
type BinaryExpr struct {
	Op    string
	Left  Expr
	Right Expr
}

func (BinaryExpr) exprNode() {}
func (b BinaryExpr) String() string {
	return fmt.Sprintf("(%s %s %s)", b.Left.String(), b.Op, b.Right.String())
}

// UnaryExpr represents a unary operation such as NOT, -, IS NULL, IS NOT NULL.
type UnaryExpr struct {
	Op   string
	Expr Expr
}

func (UnaryExpr) exprNode() {}
func (u UnaryExpr) String() string {
	switch u.Op {
	case "IS NULL", "IS NOT NULL":
		return fmt.Sprintf("(%s %s)", u.Expr.String(), u.Op)
	default:
		return fmt.Sprintf("(%s %s)", u.Op, u.Expr.String())
	}
}

// InExpr represents `expr [NOT] IN (list...)`.
type InExpr struct {
	Expr Expr
	List []Expr
	Not  bool
}

func (InExpr) exprNode() {}
func (i InExpr) String() string {
	op := "IN"
	if i.Not {
		op = "NOT IN"
	}
	return fmt.Sprintf("(%s %s (...))", i.Expr.String(), op)
}

// FuncCallExpr represents a SQL aggregate function call such as COUNT(*), SUM(col), AVG(col), MIN(col), MAX(col).
type FuncCallExpr struct {
	Name     string // uppercase function name: COUNT, SUM, AVG, MIN, MAX
	Args     []Expr
	Star     bool
	Distinct bool
}

func (FuncCallExpr) exprNode() {}
func (f FuncCallExpr) String() string {
	if f.Star {
		return f.Name + "(*)"
	}
	prefix := ""
	if f.Distinct {
		prefix = "DISTINCT "
	}
	if len(f.Args) == 1 {
		return fmt.Sprintf("%s(%s%s)", f.Name, prefix, f.Args[0].String())
	}
	return f.Name + "(...)"
}
