package planner

import (
	"fmt"
	"strings"

	"github.com/surajvsk/pg-crossdb/internal/catalog"
	"github.com/surajvsk/pg-crossdb/internal/parser"
	"github.com/surajvsk/pg-crossdb/internal/validator"
)

// ColumnSchema describes one column flowing between plan/execution operators.
type ColumnSchema struct {
	TableAlias string
	ColumnName string
	OutputName string
	TypeOID    uint32
}

// LogicalPlan represents a relational algebra node before physical operator selection.
type LogicalPlan interface {
	Schema() []ColumnSchema
	Explain(indent int) string
}

// PhysicalPlan represents an executable physical operator tree.
type PhysicalPlan interface {
	Schema() []ColumnSchema
	Explain(indent int) string
}

// --- Logical Operators ---

type LogicalScan struct {
	Table        *validator.BoundTable
	Columns      []catalog.ColumnMeta // nil/empty means all table columns
	RemoteFilter parser.Expr
	RemoteLimit  *int64
}

func (s *LogicalScan) EffectiveColumns() []catalog.ColumnMeta {
	if len(s.Columns) > 0 {
		return s.Columns
	}
	return s.Table.Meta.Columns
}

func (s *LogicalScan) Schema() []ColumnSchema {
	cols := s.EffectiveColumns()
	out := make([]ColumnSchema, len(cols))
	for i, c := range cols {
		out[i] = ColumnSchema{
			TableAlias: s.Table.Alias,
			ColumnName: c.Name,
			OutputName: c.Name,
			TypeOID:    c.TypeOID,
		}
	}
	return out
}

func (s *LogicalScan) Explain(indent int) string {
	pad := strings.Repeat("  ", indent)
	return fmt.Sprintf("%sLogicalScan(%s.%s.%s AS %s)", pad, s.Table.Meta.DatabaseAlias, s.Table.Meta.Schema, s.Table.Meta.Name, s.Table.Alias)
}

type LogicalJoin struct {
	JoinType  parser.JoinType
	Left      LogicalPlan
	Right     LogicalPlan
	Condition parser.Expr
}

func (j *LogicalJoin) Schema() []ColumnSchema {
	left := j.Left.Schema()
	right := j.Right.Schema()
	out := make([]ColumnSchema, 0, len(left)+len(right))
	out = append(out, left...)
	out = append(out, right...)
	return out
}

func (j *LogicalJoin) Explain(indent int) string {
	pad := strings.Repeat("  ", indent)
	return fmt.Sprintf("%sLogicalJoin(%s ON %s)\n%s\n%s",
		pad, j.JoinType, j.Condition.String(), j.Left.Explain(indent+1), j.Right.Explain(indent+1))
}

type LogicalFilter struct {
	Input     LogicalPlan
	Predicate parser.Expr
}

func (f *LogicalFilter) Schema() []ColumnSchema { return f.Input.Schema() }
func (f *LogicalFilter) Explain(indent int) string {
	pad := strings.Repeat("  ", indent)
	return fmt.Sprintf("%sLogicalFilter(%s)\n%s", pad, f.Predicate.String(), f.Input.Explain(indent+1))
}

type LogicalSort struct {
	Input   LogicalPlan
	OrderBy []parser.OrderByItem
}

func (s *LogicalSort) Schema() []ColumnSchema { return s.Input.Schema() }
func (s *LogicalSort) Explain(indent int) string {
	pad := strings.Repeat("  ", indent)
	parts := make([]string, len(s.OrderBy))
	for i, ob := range s.OrderBy {
		dir := "ASC"
		if ob.Desc {
			dir = "DESC"
		}
		parts[i] = ob.Expr.String() + " " + dir
	}
	return fmt.Sprintf("%sLogicalSort(%s)\n%s", pad, strings.Join(parts, ", "), s.Input.Explain(indent+1))
}

type LogicalProject struct {
	Input   LogicalPlan
	Columns []validator.BoundColumn
}

func (p *LogicalProject) Schema() []ColumnSchema {
	out := make([]ColumnSchema, len(p.Columns))
	for i, c := range p.Columns {
		out[i] = ColumnSchema{
			TableAlias: c.TableAlias,
			ColumnName: c.Column.Name,
			OutputName: c.OutputName,
			TypeOID:    c.Column.TypeOID,
		}
	}
	return out
}

func (p *LogicalProject) Explain(indent int) string {
	pad := strings.Repeat("  ", indent)
	names := make([]string, len(p.Columns))
	for i, c := range p.Columns {
		names[i] = c.OutputName
	}
	return fmt.Sprintf("%sLogicalProject(%s)\n%s", pad, strings.Join(names, ", "), p.Input.Explain(indent+1))
}

type LogicalLimit struct {
	Input  LogicalPlan
	Limit  *int64
	Offset *int64
}

func (l *LogicalLimit) Schema() []ColumnSchema { return l.Input.Schema() }
func (l *LogicalLimit) Explain(indent int) string {
	pad := strings.Repeat("  ", indent)
	return fmt.Sprintf("%sLogicalLimit(limit=%v, offset=%v)\n%s", pad, l.Limit, l.Offset, l.Input.Explain(indent+1))
}

type LogicalAggregate struct {
	Input   LogicalPlan
	GroupBy []parser.Expr
	Outputs []validator.BoundColumn
	Having  parser.Expr
}

func (a *LogicalAggregate) Schema() []ColumnSchema {
	out := make([]ColumnSchema, len(a.Outputs))
	for i, c := range a.Outputs {
		out[i] = ColumnSchema{
			TableAlias: c.TableAlias,
			ColumnName: c.Column.Name,
			OutputName: c.OutputName,
			TypeOID:    c.Column.TypeOID,
		}
	}
	return out
}

func (a *LogicalAggregate) Explain(indent int) string {
	pad := strings.Repeat("  ", indent)
	var groups []string
	for _, g := range a.GroupBy {
		groups = append(groups, g.String())
	}
	return fmt.Sprintf("%sLogicalAggregate(group_by=[%s])\n%s", pad, strings.Join(groups, ", "), a.Input.Explain(indent+1))
}

type LogicalDistinct struct {
	Input LogicalPlan
}

func (d *LogicalDistinct) Schema() []ColumnSchema { return d.Input.Schema() }
func (d *LogicalDistinct) Explain(indent int) string {
	pad := strings.Repeat("  ", indent)
	return fmt.Sprintf("%sLogicalDistinct\n%s", pad, d.Input.Explain(indent+1))
}

// --- Physical Operators ---

type PhysicalRemoteScan struct {
	DatabaseAlias string
	SchemaName    string
	TableName     string
	TableAlias    string
	Columns       []catalog.ColumnMeta
	RemoteSQL     string
	RemoteArgs    []any
	EstimatedRows int64
}

func (s *PhysicalRemoteScan) Schema() []ColumnSchema {
	out := make([]ColumnSchema, len(s.Columns))
	for i, c := range s.Columns {
		out[i] = ColumnSchema{
			TableAlias: s.TableAlias,
			ColumnName: c.Name,
			OutputName: c.Name,
			TypeOID:    c.TypeOID,
		}
	}
	return out
}

func (s *PhysicalRemoteScan) Explain(indent int) string {
	pad := strings.Repeat("  ", indent)
	return fmt.Sprintf("%sRemoteScan on %s.%s.%s AS %s (est_rows=%d)\n%s  Remote SQL: %s",
		pad, s.DatabaseAlias, s.SchemaName, s.TableName, s.TableAlias, s.EstimatedRows, pad, s.RemoteSQL)
}

type PhysicalHashJoin struct {
	JoinType parser.JoinType
	Left     PhysicalPlan
	Right    PhysicalPlan
	LeftKey  parser.ColumnRef
	RightKey parser.ColumnRef
	Residual parser.Expr
}

func (j *PhysicalHashJoin) Schema() []ColumnSchema {
	left := j.Left.Schema()
	right := j.Right.Schema()
	out := make([]ColumnSchema, 0, len(left)+len(right))
	out = append(out, left...)
	out = append(out, right...)
	return out
}

func (j *PhysicalHashJoin) Explain(indent int) string {
	pad := strings.Repeat("  ", indent)
	res := ""
	if j.Residual != nil {
		res = fmt.Sprintf(" AND %s", j.Residual.String())
	}
	return fmt.Sprintf("%sHashJoin (%s ON %s = %s%s)\n%s\n%s",
		pad, j.JoinType, j.LeftKey.String(), j.RightKey.String(), res,
		j.Left.Explain(indent+1), j.Right.Explain(indent+1))
}

type PhysicalNestedLoopJoin struct {
	JoinType  parser.JoinType
	Left      PhysicalPlan
	Right     PhysicalPlan
	Condition parser.Expr
}

func (j *PhysicalNestedLoopJoin) Schema() []ColumnSchema {
	left := j.Left.Schema()
	right := j.Right.Schema()
	out := make([]ColumnSchema, 0, len(left)+len(right))
	out = append(out, left...)
	out = append(out, right...)
	return out
}

func (j *PhysicalNestedLoopJoin) Explain(indent int) string {
	pad := strings.Repeat("  ", indent)
	return fmt.Sprintf("%sNestedLoopJoin (%s ON %s)\n%s\n%s",
		pad, j.JoinType, j.Condition.String(),
		j.Left.Explain(indent+1), j.Right.Explain(indent+1))
}

type PhysicalFilter struct {
	Input     PhysicalPlan
	Predicate parser.Expr
}

func (f *PhysicalFilter) Schema() []ColumnSchema { return f.Input.Schema() }
func (f *PhysicalFilter) Explain(indent int) string {
	pad := strings.Repeat("  ", indent)
	return fmt.Sprintf("%sFilter (%s)\n%s", pad, f.Predicate.String(), f.Input.Explain(indent+1))
}

type PhysicalSort struct {
	Input   PhysicalPlan
	OrderBy []parser.OrderByItem
}

func (s *PhysicalSort) Schema() []ColumnSchema { return s.Input.Schema() }
func (s *PhysicalSort) Explain(indent int) string {
	pad := strings.Repeat("  ", indent)
	parts := make([]string, len(s.OrderBy))
	for i, ob := range s.OrderBy {
		dir := "ASC"
		if ob.Desc {
			dir = "DESC"
		}
		parts[i] = ob.Expr.String() + " " + dir
	}
	return fmt.Sprintf("%sSort (%s)\n%s", pad, strings.Join(parts, ", "), s.Input.Explain(indent+1))
}

type PhysicalProject struct {
	Input   PhysicalPlan
	Columns []validator.BoundColumn
}

func (p *PhysicalProject) Schema() []ColumnSchema {
	out := make([]ColumnSchema, len(p.Columns))
	for i, c := range p.Columns {
		out[i] = ColumnSchema{
			TableAlias: c.TableAlias,
			ColumnName: c.Column.Name,
			OutputName: c.OutputName,
			TypeOID:    c.Column.TypeOID,
		}
	}
	return out
}

func (p *PhysicalProject) Explain(indent int) string {
	pad := strings.Repeat("  ", indent)
	names := make([]string, len(p.Columns))
	for i, c := range p.Columns {
		names[i] = c.OutputName
	}
	return fmt.Sprintf("%sProjection (%s)\n%s", pad, strings.Join(names, ", "), p.Input.Explain(indent+1))
}

type PhysicalLimit struct {
	Input  PhysicalPlan
	Limit  *int64
	Offset *int64
}

func (l *PhysicalLimit) Schema() []ColumnSchema { return l.Input.Schema() }
func (l *PhysicalLimit) Explain(indent int) string {
	pad := strings.Repeat("  ", indent)
	var parts []string
	if l.Limit != nil {
		parts = append(parts, fmt.Sprintf("LIMIT %d", *l.Limit))
	}
	if l.Offset != nil {
		parts = append(parts, fmt.Sprintf("OFFSET %d", *l.Offset))
	}
	return fmt.Sprintf("%sLimit (%s)\n%s", pad, strings.Join(parts, " "), l.Input.Explain(indent+1))
}

type PhysicalAggregate struct {
	Input   PhysicalPlan
	GroupBy []parser.Expr
	Outputs []validator.BoundColumn
	Having  parser.Expr
}

func (a *PhysicalAggregate) Schema() []ColumnSchema {
	out := make([]ColumnSchema, len(a.Outputs))
	for i, c := range a.Outputs {
		out[i] = ColumnSchema{
			TableAlias: c.TableAlias,
			ColumnName: c.Column.Name,
			OutputName: c.OutputName,
			TypeOID:    c.Column.TypeOID,
		}
	}
	return out
}

func (a *PhysicalAggregate) Explain(indent int) string {
	pad := strings.Repeat("  ", indent)
	var groups []string
	for _, g := range a.GroupBy {
		groups = append(groups, g.String())
	}
	having := ""
	if a.Having != nil {
		having = fmt.Sprintf(" HAVING %s", a.Having.String())
	}
	return fmt.Sprintf("%sHashAggregate (GROUP BY [%s]%s)\n%s", pad, strings.Join(groups, ", "), having, a.Input.Explain(indent+1))
}

type PhysicalDistinct struct {
	Input PhysicalPlan
}

func (d *PhysicalDistinct) Schema() []ColumnSchema { return d.Input.Schema() }
func (d *PhysicalDistinct) Explain(indent int) string {
	pad := strings.Repeat("  ", indent)
	return fmt.Sprintf("%sDistinct\n%s", pad, d.Input.Explain(indent+1))
}
