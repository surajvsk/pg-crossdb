package validator

import (
	"context"
	"fmt"
	"strings"

	"github.com/surajvsk/pg-crossdb/internal/catalog"
	"github.com/surajvsk/pg-crossdb/internal/parser"
	"github.com/surajvsk/pg-crossdb/internal/result"
)

// ValidatedQuery is the fully bound and validated output ready for logical planning.
type ValidatedQuery struct {
	Statement     *parser.SelectStatement
	Tables        map[string]*BoundTable // keyed by lowercase effective alias
	TableOrder    []*BoundTable
	OutputColumns []BoundColumn
	HasAggregates bool
}

// Validator validates parsed SQL statements against the catalog.
type Validator struct {
	catalog *catalog.Catalog
}

// NewValidator creates a Validator backed by cat.
func NewValidator(cat *catalog.Catalog) *Validator {
	return &Validator{catalog: cat}
}

// Validate resolves all table/column references and checks SQL semantics and type compatibility.
func (v *Validator) Validate(ctx context.Context, stmt *parser.SelectStatement) (*ValidatedQuery, error) {
	if stmt == nil {
		return nil, result.SyntaxError("nil statement")
	}

	scope, err := v.resolveTables(ctx, stmt)
	if err != nil {
		return nil, err
	}

	// Validate JOIN ON conditions
	for _, j := range stmt.Joins {
		if j.Condition == nil {
			return nil, result.SyntaxError(fmt.Sprintf("JOIN %s requires an ON condition", j.Table.EffectiveName()))
		}
		if _, err := validateExpr(scope, j.Condition, nil); err != nil {
			return nil, err
		}
	}

	// Validate WHERE clause
	if stmt.Where != nil {
		if containsAggregate(stmt.Where) {
			return nil, result.NewError("42803", "aggregate functions are not allowed in WHERE; use HAVING")
		}
		if _, err := validateExpr(scope, stmt.Where, nil); err != nil {
			return nil, err
		}
	}

	// Validate GROUP BY expressions
	for _, gExpr := range stmt.GroupBy {
		if _, err := validateExpr(scope, gExpr, nil); err != nil {
			return nil, err
		}
	}

	// Validate SELECT targets & expand wildcards (* / alias.*)
	outputCols, outputAliases, hasAgg, err := validateTargets(scope, stmt.Targets)
	if err != nil {
		return nil, err
	}

	// Validate HAVING clause
	if stmt.Having != nil {
		if _, err := validateExpr(scope, stmt.Having, outputAliases); err != nil {
			return nil, err
		}
	}

	// Validate ORDER BY expressions (may reference output aliases or table columns)
	for _, ob := range stmt.OrderBy {
		if _, err := validateExpr(scope, ob.Expr, outputAliases); err != nil {
			return nil, err
		}
	}

	return &ValidatedQuery{
		Statement:     stmt,
		Tables:        scope.byAlias,
		TableOrder:    scope.order,
		OutputColumns: outputCols,
		HasAggregates: hasAgg || len(stmt.GroupBy) > 0 || stmt.Having != nil,
	}, nil
}

func validateTargets(scope *tableScope, targets []parser.SelectTarget) ([]BoundColumn, map[string]BoundColumn, bool, error) {
	var out []BoundColumn
	aliases := make(map[string]BoundColumn)
	hasAgg := false

	for _, t := range targets {
		if t.Star {
			if t.StarTable != "" {
				bt, ok := scope.get(t.StarTable)
				if !ok {
					return nil, nil, false, result.NewError("42P01",
						fmt.Sprintf("missing FROM-clause entry for table %q", t.StarTable),
					)
				}
				for _, col := range bt.Meta.Columns {
					bc := BoundColumn{
						OutputName: col.Name,
						TableAlias: bt.Alias,
						Column:     col,
						Expr:       parser.ColumnRef{Table: bt.Alias, Column: col.Name},
					}
					out = append(out, bc)
					aliases[strings.ToLower(bc.OutputName)] = bc
				}
			} else {
				for _, bt := range scope.order {
					for _, col := range bt.Meta.Columns {
						bc := BoundColumn{
							OutputName: col.Name,
							TableAlias: bt.Alias,
							Column:     col,
							Expr:       parser.ColumnRef{Table: bt.Alias, Column: col.Name},
						}
						out = append(out, bc)
						aliases[strings.ToLower(bc.OutputName)] = bc
					}
				}
			}
			continue
		}

		if cr, ok := t.Expr.(parser.ColumnRef); ok {
			bt, col, err := resolveColumnRef(scope, cr)
			if err != nil {
				return nil, nil, false, err
			}
			outName := col.Name
			if t.Alias != "" {
				outName = t.Alias
			}
			bc := BoundColumn{
				OutputName: outName,
				TableAlias: bt.Alias,
				Column:     col,
				Expr:       parser.ColumnRef{Table: bt.Alias, Column: col.Name},
			}
			out = append(out, bc)
			aliases[strings.ToLower(bc.OutputName)] = bc
			continue
		}

		if fc, ok := t.Expr.(parser.FuncCallExpr); ok {
			hasAgg = true
			if _, err := validateExpr(scope, fc, nil); err != nil {
				return nil, nil, false, err
			}
			outName := strings.ToLower(fc.Name)
			if t.Alias != "" {
				outName = t.Alias
			}
			oid := inferFuncTypeOID(scope, fc)
			bc := BoundColumn{
				OutputName: outName,
				Column: catalog.ColumnMeta{
					Name:    outName,
					TypeOID: oid,
				},
				Expr: fc,
			}
			out = append(out, bc)
			aliases[strings.ToLower(bc.OutputName)] = bc
			continue
		}

		// Literal or compound expression in SELECT list
		if containsAggregate(t.Expr) {
			hasAgg = true
		}
		if _, err := validateExpr(scope, t.Expr, nil); err != nil {
			return nil, nil, false, err
		}
		outName := t.Alias
		if outName == "" {
			outName = "?column?"
		}
		bc := BoundColumn{
			OutputName: outName,
			Column: catalog.ColumnMeta{
				Name:    outName,
				TypeOID: result.OIDText,
			},
			Expr: t.Expr,
		}
		out = append(out, bc)
		aliases[strings.ToLower(bc.OutputName)] = bc
	}

	return out, aliases, hasAgg, nil
}
