package optimizer

import (
	"strings"

	"github.com/surajvsk/pg-crossdb/internal/catalog"
	"github.com/surajvsk/pg-crossdb/internal/parser"
	"github.com/surajvsk/pg-crossdb/internal/planner"
)

// pushdownPredicates pushes safe single-table WHERE conjuncts down into LogicalScan.RemoteFilter.
// Respects LEFT JOIN semantics: predicates on the right (nullable) side of a LEFT JOIN
// are NOT pushed below the join so outer-join NULL-extension semantics remain exact.
func pushdownPredicates(lp planner.LogicalPlan) planner.LogicalPlan {
	switch n := lp.(type) {
	case *planner.LogicalFilter:
		conjuncts := planner.SplitConjuncts(n.Predicate)
		child, remaining := pushConjunctsInto(n.Input, conjuncts)
		child = pushdownPredicates(child)
		if len(remaining) == 0 {
			return child
		}
		return &planner.LogicalFilter{
			Input:     child,
			Predicate: planner.JoinConjuncts(remaining),
		}

	case *planner.LogicalJoin:
		return &planner.LogicalJoin{
			JoinType:  n.JoinType,
			Left:      pushdownPredicates(n.Left),
			Right:     pushdownPredicates(n.Right),
			Condition: n.Condition,
		}

	case *planner.LogicalSort:
		return &planner.LogicalSort{
			Input:   pushdownPredicates(n.Input),
			OrderBy: n.OrderBy,
		}

	case *planner.LogicalProject:
		return &planner.LogicalProject{
			Input:   pushdownPredicates(n.Input),
			Columns: n.Columns,
		}

	case *planner.LogicalLimit:
		return &planner.LogicalLimit{
			Input:  pushdownPredicates(n.Input),
			Limit:  n.Limit,
			Offset: n.Offset,
		}

	case *planner.LogicalAggregate:
		cp := *n
		cp.Input = pushdownPredicates(n.Input)
		return &cp

	case *planner.LogicalDistinct:
		return &planner.LogicalDistinct{
			Input: pushdownPredicates(n.Input),
		}

	default:
		return lp
	}
}

func pushConjunctsInto(lp planner.LogicalPlan, conjuncts []parser.Expr) (planner.LogicalPlan, []parser.Expr) {
	if len(conjuncts) == 0 {
		return lp, nil
	}

	switch n := lp.(type) {
	case *planner.LogicalScan:
		var pushable, remaining []parser.Expr
		for _, c := range conjuncts {
			if exprUsesOnlyTable(c, n.Table.Alias, n.Table.Meta) && canRenderRemote(c) {
				pushable = append(pushable, c)
			} else {
				remaining = append(remaining, c)
			}
		}
		if len(pushable) == 0 {
			return n, remaining
		}
		combined := append(planner.SplitConjuncts(n.RemoteFilter), pushable...)
		cp := *n
		cp.RemoteFilter = planner.JoinConjuncts(combined)
		return &cp, remaining

	case *planner.LogicalJoin:
		leftAliases := collectTableAliases(n.Left)
		rightAliases := collectTableAliases(n.Right)

		var leftPush, rightPush, remaining []parser.Expr
		for _, c := range conjuncts {
			refs := collectExprTables(c, lp.Schema())
			if len(refs) == 1 {
				alias := singleKey(refs)
				if leftAliases[alias] {
					// Safe for both INNER JOIN and LEFT JOIN.
					leftPush = append(leftPush, c)
					continue
				}
				if rightAliases[alias] && n.JoinType == parser.JoinInner {
					// Safe ONLY for INNER JOIN; never push WHERE across the right side of LEFT JOIN.
					rightPush = append(rightPush, c)
					continue
				}
			}
			remaining = append(remaining, c)
		}

		newLeft, remL := pushConjunctsInto(n.Left, leftPush)
		newRight, remR := pushConjunctsInto(n.Right, rightPush)
		remaining = append(remaining, remL...)
		remaining = append(remaining, remR...)

		cp := *n
		cp.Left = newLeft
		cp.Right = newRight
		return &cp, remaining

	default:
		return lp, conjuncts
	}
}

// pushdownProjections prunes each LogicalScan.Columns down to only the columns
// referenced by Projection, Sort, remaining local Filter, and Join conditions.
func pushdownProjections(lp planner.LogicalPlan) planner.LogicalPlan {
	required := make(map[string]map[string]bool) // tableAlias(lower) -> colName(lower) -> true
	collectRequiredColumns(lp, required)
	return applyScanProjections(lp, required)
}

func collectRequiredColumns(lp planner.LogicalPlan, req map[string]map[string]bool) {
	switch n := lp.(type) {
	case *planner.LogicalProject:
		for _, col := range n.Columns {
			collectExprColumns(col.Expr, n.Input.Schema(), req)
		}
		collectRequiredColumns(n.Input, req)

	case *planner.LogicalSort:
		for _, ob := range n.OrderBy {
			collectExprColumns(ob.Expr, n.Input.Schema(), req)
		}
		collectRequiredColumns(n.Input, req)

	case *planner.LogicalFilter:
		collectExprColumns(n.Predicate, n.Input.Schema(), req)
		collectRequiredColumns(n.Input, req)

	case *planner.LogicalJoin:
		collectExprColumns(n.Condition, n.Schema(), req)
		collectRequiredColumns(n.Left, req)
		collectRequiredColumns(n.Right, req)

	case *planner.LogicalLimit:
		collectRequiredColumns(n.Input, req)

	case *planner.LogicalAggregate:
		inSchema := n.Input.Schema()
		for _, g := range n.GroupBy {
			collectExprColumns(g, inSchema, req)
		}
		for _, out := range n.Outputs {
			collectExprColumns(out.Expr, inSchema, req)
		}
		if n.Having != nil {
			collectExprColumns(n.Having, inSchema, req)
		}
		collectRequiredColumns(n.Input, req)

	case *planner.LogicalDistinct:
		collectRequiredColumns(n.Input, req)
	}
}

func applyScanProjections(lp planner.LogicalPlan, req map[string]map[string]bool) planner.LogicalPlan {
	switch n := lp.(type) {
	case *planner.LogicalScan:
		needed := req[strings.ToLower(n.Table.Alias)]
		if len(needed) == 0 {
			// Keep at least one column so remote SELECT is always valid SQL.
			if len(n.Table.Meta.Columns) > 0 {
				cp := *n
				cp.Columns = []catalog.ColumnMeta{n.Table.Meta.Columns[0]}
				return &cp
			}
			return n
		}
		var pruned []catalog.ColumnMeta
		for _, col := range n.Table.Meta.Columns {
			if needed[strings.ToLower(col.Name)] {
				pruned = append(pruned, col)
			}
		}
		if len(pruned) == 0 {
			return n
		}
		cp := *n
		cp.Columns = pruned
		return &cp

	case *planner.LogicalJoin:
		cp := *n
		cp.Left = applyScanProjections(n.Left, req)
		cp.Right = applyScanProjections(n.Right, req)
		return &cp

	case *planner.LogicalFilter:
		cp := *n
		cp.Input = applyScanProjections(n.Input, req)
		return &cp

	case *planner.LogicalSort:
		cp := *n
		cp.Input = applyScanProjections(n.Input, req)
		return &cp

	case *planner.LogicalProject:
		cp := *n
		cp.Input = applyScanProjections(n.Input, req)
		return &cp

	case *planner.LogicalLimit:
		cp := *n
		cp.Input = applyScanProjections(n.Input, req)
		return &cp

	case *planner.LogicalAggregate:
		cp := *n
		cp.Input = applyScanProjections(n.Input, req)
		return &cp

	case *planner.LogicalDistinct:
		return &planner.LogicalDistinct{
			Input: applyScanProjections(n.Input, req),
		}

	default:
		return lp
	}
}

// pushdownLimit pushes LIMIT (+ OFFSET) directly into a single-table LogicalScan
// when there is no local Sort, Join, or remaining local Filter in between.
func pushdownLimit(lp planner.LogicalPlan) planner.LogicalPlan {
	lim, ok := lp.(*planner.LogicalLimit)
	if !ok || lim.Limit == nil {
		return lp
	}

	remoteLimit := *lim.Limit
	if lim.Offset != nil {
		remoteLimit += *lim.Offset
	}

	switch in := lim.Input.(type) {
	case *planner.LogicalScan:
		cpScan := *in
		cpScan.RemoteLimit = &remoteLimit
		if lim.Offset == nil || *lim.Offset == 0 {
			return &cpScan
		}
		cpLim := *lim
		cpLim.Input = &cpScan
		return &cpLim

	case *planner.LogicalProject:
		if scan, ok := in.Input.(*planner.LogicalScan); ok {
			cpScan := *scan
			cpScan.RemoteLimit = &remoteLimit
			cpProj := *in
			cpProj.Input = &cpScan
			if lim.Offset == nil || *lim.Offset == 0 {
				return &cpProj
			}
			cpLim := *lim
			cpLim.Input = &cpProj
			return &cpLim
		}
	}

	return lp
}

// --- Expression & Schema Inspection Helpers ---

func collectTableAliases(lp planner.LogicalPlan) map[string]bool {
	out := make(map[string]bool)
	switch n := lp.(type) {
	case *planner.LogicalScan:
		out[strings.ToLower(n.Table.Alias)] = true
	case *planner.LogicalJoin:
		for k := range collectTableAliases(n.Left) {
			out[k] = true
		}
		for k := range collectTableAliases(n.Right) {
			out[k] = true
		}
	case *planner.LogicalFilter:
		return collectTableAliases(n.Input)
	case *planner.LogicalSort:
		return collectTableAliases(n.Input)
	case *planner.LogicalProject:
		return collectTableAliases(n.Input)
	case *planner.LogicalLimit:
		return collectTableAliases(n.Input)
	}
	return out
}

func collectExprTables(expr parser.Expr, schema []planner.ColumnSchema) map[string]bool {
	req := make(map[string]map[string]bool)
	collectExprColumns(expr, schema, req)
	tables := make(map[string]bool, len(req))
	for t := range req {
		tables[t] = true
	}
	return tables
}

func collectExprColumns(expr parser.Expr, schema []planner.ColumnSchema, req map[string]map[string]bool) {
	if expr == nil {
		return
	}
	switch e := expr.(type) {
	case parser.ColumnRef:
		alias := strings.ToLower(e.Table)
		col := strings.ToLower(e.Column)
		if alias == "" {
			for _, s := range schema {
				if strings.EqualFold(s.ColumnName, e.Column) {
					alias = strings.ToLower(s.TableAlias)
					break
				}
			}
		}
		if alias != "" {
			if req[alias] == nil {
				req[alias] = make(map[string]bool)
			}
			req[alias][col] = true
		}

	case parser.UnaryExpr:
		collectExprColumns(e.Expr, schema, req)

	case parser.BinaryExpr:
		collectExprColumns(e.Left, schema, req)
		collectExprColumns(e.Right, schema, req)

	case parser.InExpr:
		collectExprColumns(e.Expr, schema, req)
		for _, item := range e.List {
			collectExprColumns(item, schema, req)
		}

	case parser.FuncCallExpr:
		for _, arg := range e.Args {
			collectExprColumns(arg, schema, req)
		}
	}
}

func exprUsesOnlyTable(expr parser.Expr, tableAlias string, meta *catalog.TableMeta) bool {
	if expr == nil {
		return false
	}
	switch e := expr.(type) {
	case parser.ColumnRef:
		if e.Table != "" {
			return strings.EqualFold(e.Table, tableAlias)
		}
		_, ok := meta.FindColumn(e.Column)
		return ok
	case parser.Literal:
		return true
	case parser.UnaryExpr:
		return exprUsesOnlyTable(e.Expr, tableAlias, meta)
	case parser.BinaryExpr:
		return exprUsesOnlyTable(e.Left, tableAlias, meta) && exprUsesOnlyTable(e.Right, tableAlias, meta)
	case parser.InExpr:
		if !exprUsesOnlyTable(e.Expr, tableAlias, meta) {
			return false
		}
		for _, item := range e.List {
			if !exprUsesOnlyTable(item, tableAlias, meta) {
				return false
			}
		}
		return true
	default:
		return false
	}
}

func canRenderRemote(expr parser.Expr) bool {
	var args []any
	_, _, err := planner.RenderRemoteExpr(expr, &args)
	return err == nil
}

func singleKey(m map[string]bool) string {
	for k := range m {
		return k
	}
	return ""
}
