package optimizer

import (
	"github.com/surajvsk/pg-crossdb/internal/planner"
)

// Optimize applies PG CrossDB's safe logical optimization passes in order:
//  1. Predicate pushdown (push single-table WHERE filters to source databases)
//  2. Projection pushdown (fetch only required columns from each source database)
//  3. Safe LIMIT pushdown (push LIMIT on direct single-table scans)
//  4. Cost-based INNER JOIN build-side selection (smaller side on right/build side)
func Optimize(lp planner.LogicalPlan) planner.LogicalPlan {
	if lp == nil {
		return nil
	}
	lp = pushdownPredicates(lp)
	lp = pushdownProjections(lp)
	lp = pushdownLimit(lp)
	lp = optimizeJoinOrder(lp)
	return lp
}
