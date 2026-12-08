package optimizer

import (
	"context"
	"strings"
	"testing"
	"time"

	"github.com/surajvsk/pg-crossdb/internal/catalog"
	"github.com/surajvsk/pg-crossdb/internal/parser"
	"github.com/surajvsk/pg-crossdb/internal/planner"
	"github.com/surajvsk/pg-crossdb/internal/result"
	"github.com/surajvsk/pg-crossdb/internal/validator"
)

func testCatalog() *catalog.Catalog {
	cat := catalog.NewCatalog(nil, nil, time.Minute)
	cat.RegisterStaticTable(&catalog.TableMeta{
		DatabaseAlias: "database1",
		Schema:        "public",
		Name:          "users",
		EstimatedRows: 100,
		Columns: []catalog.ColumnMeta{
			{Name: "id", TypeOID: result.OIDInt8},
			{Name: "name", TypeOID: result.OIDVarchar},
			{Name: "email", TypeOID: result.OIDVarchar},
			{Name: "status", TypeOID: result.OIDVarchar},
		},
	})
	cat.RegisterStaticTable(&catalog.TableMeta{
		DatabaseAlias: "database2",
		Schema:        "public",
		Name:          "orders",
		EstimatedRows: 50000,
		Columns: []catalog.ColumnMeta{
			{Name: "order_id", TypeOID: result.OIDInt8},
			{Name: "user_id", TypeOID: result.OIDInt8},
			{Name: "total_amount", TypeOID: result.OIDNumeric},
			{Name: "notes", TypeOID: result.OIDText},
		},
	})
	return cat
}

func planAndOptimize(t *testing.T, sql string) (planner.LogicalPlan, planner.PhysicalPlan) {
	t.Helper()
	stmt, err := parser.Parse(sql)
	if err != nil {
		t.Fatalf("Parse() error: %v", err)
	}
	vq, err := validator.NewValidator(testCatalog()).Validate(context.Background(), stmt)
	if err != nil {
		t.Fatalf("Validate() error: %v", err)
	}
	lp, err := planner.BuildLogicalPlan(vq)
	if err != nil {
		t.Fatalf("BuildLogicalPlan() error: %v", err)
	}
	optLP := Optimize(lp)
	pp, err := planner.BuildPhysicalPlan(optLP)
	if err != nil {
		t.Fatalf("BuildPhysicalPlan() error: %v", err)
	}
	return optLP, pp
}

func TestOptimizeMVPAcceptanceQueryPushdownsAndJoinOrder(t *testing.T) {
	sql := `
SELECT
    u.id,
    u.name,
    u.email,
    o.order_id,
    o.total_amount
FROM database1.users AS u
INNER JOIN database2.orders AS o
    ON u.id = o.user_id
WHERE u.status = 'active'
ORDER BY o.total_amount DESC;
`
	optLP, pp := planAndOptimize(t, sql)
	explain := pp.Explain(0)

	// 1. Predicate pushdown: u.status = 'active' pushed to database1.users; local Filter eliminated.
	if strings.Contains(explain, "Filter (") {
		t.Errorf("expected local Filter to be eliminated after predicate pushdown, got:\n%s", explain)
	}
	if !strings.Contains(explain, `WHERE ("status" = $1)`) {
		t.Errorf("expected remote WHERE pushdown on users, got:\n%s", explain)
	}

	// 2. Projection pushdown: users fetches only id, name, email (NOT status); orders fetches only order_id, user_id, total_amount (NOT notes).
	if !strings.Contains(explain, `SELECT "id", "name", "email" FROM "public"."users"`) {
		t.Errorf("expected pruned users projection, got:\n%s", explain)
	}
	if strings.Contains(explain, `"notes"`) {
		t.Errorf("expected unused column 'notes' to be pruned from orders scan, got:\n%s", explain)
	}

	// 3. Join ordering: users (est 20 rows after filter) is smaller than orders (50000),
	// so users should be placed on the right (HashJoin build side).
	proj := pp.(*planner.PhysicalProject)
	sortNode := proj.Input.(*planner.PhysicalSort)
	hj, ok := sortNode.Input.(*planner.PhysicalHashJoin)
	if !ok {
		t.Fatalf("expected PhysicalHashJoin, got %T", sortNode.Input)
	}
	rightScan, ok := hj.Right.(*planner.PhysicalRemoteScan)
	if !ok || rightScan.TableName != "users" {
		t.Errorf("expected smaller 'users' table on HashJoin build (right) side, got: %s", hj.Right.Explain(0))
	}

	cost := EstimateCost(optLP)
	if cost.TotalCost <= 0 || cost.TransferBytes <= 0 {
		t.Errorf("expected positive cost estimate, got: %+v", cost)
	}
}

func TestLeftJoinDoesNotPushRightSideWhereOrSwapSides(t *testing.T) {
	sql := `
SELECT u.name, o.order_id
FROM database1.users u
LEFT JOIN database2.orders o ON u.id = o.user_id
WHERE u.status = 'active' AND o.order_id IS NULL;
`
	_, pp := planAndOptimize(t, sql)
	explain := pp.Explain(0)

	// Left-side predicate MUST be pushed down to users.
	if !strings.Contains(explain, `WHERE ("status" = $1)`) {
		t.Errorf("expected left-side predicate pushed to users, got:\n%s", explain)
	}
	// Right-side predicate (o.order_id IS NULL) MUST stay in local Filter above LEFT JOIN!
	if !strings.Contains(explain, "Filter ((o.order_id IS NULL))") {
		t.Errorf("expected right-side LEFT JOIN predicate to remain in local Filter, got:\n%s", explain)
	}
	// LEFT JOIN sides MUST NOT be swapped even though users < orders!
	proj := pp.(*planner.PhysicalProject)
	filt := proj.Input.(*planner.PhysicalFilter)
	hj := filt.Input.(*planner.PhysicalHashJoin)
	leftScan := hj.Left.(*planner.PhysicalRemoteScan)
	if leftScan.TableName != "users" {
		t.Errorf("LEFT JOIN left side must remain 'users', got %q", leftScan.TableName)
	}
}

func TestSafeLimitPushdown(t *testing.T) {
	// Direct single-table scan -> LIMIT pushed down
	_, pp1 := planAndOptimize(t, "SELECT u.name FROM database1.users u LIMIT 5;")
	if !strings.Contains(pp1.Explain(0), `LIMIT 5`) {
		t.Errorf("expected remote LIMIT 5 pushdown on simple scan, got:\n%s", pp1.Explain(0))
	}

	// Scan with ORDER BY -> LIMIT must NOT be pushed into RemoteScan (sort happens locally)
	_, pp2 := planAndOptimize(t, "SELECT u.name FROM database1.users u ORDER BY u.name DESC LIMIT 5;")
	if strings.Contains(pp2.Explain(0), `Remote SQL: SELECT "name" FROM "public"."users" LIMIT 5`) {
		t.Errorf("LIMIT must not be pushed below local Sort, got:\n%s", pp2.Explain(0))
	}
}
