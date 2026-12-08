package optimizer

import (
	"github.com/surajvsk/pg-crossdb/internal/parser"
	"github.com/surajvsk/pg-crossdb/internal/planner"
)

// optimizeJoinOrder reorders INNER JOIN inputs so the smaller estimated side
// is placed on the right (the HashJoin build side), minimizing hash-table memory.
// LEFT JOIN order is never swapped so outer-join semantics remain unchanged.
func optimizeJoinOrder(lp planner.LogicalPlan) planner.LogicalPlan {
	switch n := lp.(type) {
	case *planner.LogicalJoin:
		left := optimizeJoinOrder(n.Left)
		right := optimizeJoinOrder(n.Right)

		cp := *n
		cp.Left = left
		cp.Right = right

		if n.JoinType == parser.JoinInner {
			leftRows := EstimateCost(left).EstimatedRows
			rightRows := EstimateCost(right).EstimatedRows
			if leftRows < rightRows {
				cp.Left = right
				cp.Right = left
			}
		}
		return &cp

	case *planner.LogicalFilter:
		cp := *n
		cp.Input = optimizeJoinOrder(n.Input)
		return &cp

	case *planner.LogicalSort:
		cp := *n
		cp.Input = optimizeJoinOrder(n.Input)
		return &cp

	case *planner.LogicalProject:
		cp := *n
		cp.Input = optimizeJoinOrder(n.Input)
		return &cp

	case *planner.LogicalLimit:
		cp := *n
		cp.Input = optimizeJoinOrder(n.Input)
		return &cp

	case *planner.LogicalAggregate:
		cp := *n
		cp.Input = optimizeJoinOrder(n.Input)
		return &cp

	case *planner.LogicalDistinct:
		return &planner.LogicalDistinct{
			Input: optimizeJoinOrder(n.Input),
		}

	default:
		return lp
	}
}
