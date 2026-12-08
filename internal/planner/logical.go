package planner

import (
	"fmt"
	"strings"

	"github.com/surajvsk/pg-crossdb/internal/parser"
	"github.com/surajvsk/pg-crossdb/internal/validator"
)

// BuildLogicalPlan translates a validated query into a relational algebra logical plan tree.
func BuildLogicalPlan(vq *validator.ValidatedQuery) (LogicalPlan, error) {
	if vq == nil || vq.Statement == nil || len(vq.TableOrder) == 0 {
		return nil, fmt.Errorf("validated query is empty")
	}

	var plan LogicalPlan = &LogicalScan{
		Table: vq.TableOrder[0],
	}

	for i, j := range vq.Statement.Joins {
		rightTable := vq.TableOrder[i+1]
		plan = &LogicalJoin{
			JoinType:  j.Type,
			Left:      plan,
			Right:     &LogicalScan{Table: rightTable},
			Condition: j.Condition,
		}
	}

	if vq.Statement.Where != nil {
		plan = &LogicalFilter{
			Input:     plan,
			Predicate: vq.Statement.Where,
		}
	}

	if vq.HasAggregates {
		plan = &LogicalAggregate{
			Input:   plan,
			GroupBy: vq.Statement.GroupBy,
			Outputs: vq.OutputColumns,
			Having:  vq.Statement.Having,
		}
		if vq.Statement.Distinct {
			plan = &LogicalDistinct{Input: plan}
		}
		if len(vq.Statement.OrderBy) > 0 {
			plan = &LogicalSort{
				Input:   plan,
				OrderBy: vq.Statement.OrderBy,
			}
		}
	} else {
		// Resolve ORDER BY references to output aliases before sorting so Sort can run
		// on full input rows (even if an ORDER BY column is not projected).
		if len(vq.Statement.OrderBy) > 0 {
			aliasMap := make(map[string]parser.Expr, len(vq.OutputColumns))
			for _, oc := range vq.OutputColumns {
				aliasMap[strings.ToLower(oc.OutputName)] = oc.Expr
			}
			resolvedOrder := make([]parser.OrderByItem, len(vq.Statement.OrderBy))
			for i, ob := range vq.Statement.OrderBy {
				if cr, ok := ob.Expr.(parser.ColumnRef); ok && cr.Table == "" {
					if target, exists := aliasMap[strings.ToLower(cr.Column)]; exists {
						ob.Expr = target
					}
				}
				resolvedOrder[i] = ob
			}
			plan = &LogicalSort{
				Input:   plan,
				OrderBy: resolvedOrder,
			}
		}

		plan = &LogicalProject{
			Input:   plan,
			Columns: vq.OutputColumns,
		}

		if vq.Statement.Distinct {
			plan = &LogicalDistinct{Input: plan}
		}
	}

	if vq.Statement.Limit != nil || vq.Statement.Offset != nil {
		plan = &LogicalLimit{
			Input:  plan,
			Limit:  vq.Statement.Limit,
			Offset: vq.Statement.Offset,
		}
	}

	return plan, nil
}
