package planner

import (
	"context"
	"strings"
	"testing"
	"time"

	"github.com/surajvsk/pg-crossdb/internal/catalog"
	"github.com/surajvsk/pg-crossdb/internal/parser"
	"github.com/surajvsk/pg-crossdb/internal/result"
	"github.com/surajvsk/pg-crossdb/internal/validator"
)

func sampleCatalog() *catalog.Catalog {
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
		EstimatedRows: 500,
		Columns: []catalog.ColumnMeta{
			{Name: "order_id", TypeOID: result.OIDInt8},
			{Name: "user_id", TypeOID: result.OIDInt8},
			{Name: "total_amount", TypeOID: result.OIDNumeric},
		},
	})
	return cat
}

func TestBuildPhysicalPlanEquiJoinUsesHashJoin(t *testing.T) {
	sql := `
SELECT u.id, u.name, u.email, o.order_id, o.total_amount
FROM database1.users AS u
INNER JOIN database2.orders AS o ON u.id = o.user_id
WHERE u.status = 'active'
ORDER BY o.total_amount DESC;
`
	stmt, err := parser.Parse(sql)
	if err != nil {
		t.Fatalf("Parse() error: %v", err)
	}
	vq, err := validator.NewValidator(sampleCatalog()).Validate(context.Background(), stmt)
	if err != nil {
		t.Fatalf("Validate() error: %v", err)
	}
	lp, err := BuildLogicalPlan(vq)
	if err != nil {
		t.Fatalf("BuildLogicalPlan() error: %v", err)
	}
	pp, err := BuildPhysicalPlan(lp)
	if err != nil {
		t.Fatalf("BuildPhysicalPlan() error: %v", err)
	}

	explain := pp.Explain(0)
	for _, want := range []string{"Projection", "Sort", "Filter", "HashJoin", "RemoteScan on database1.public.users", "RemoteScan on database2.public.orders"} {
		if !strings.Contains(explain, want) {
			t.Errorf("EXPLAIN missing %q:\n%s", want, explain)
		}
	}

	rs := FormatExplain(pp)
	if len(rs.Rows) == 0 || rs.Columns[0].Name != "QUERY PLAN" {
		t.Fatalf("unexpected FormatExplain result: %+v", rs)
	}
}

func TestBuildPhysicalPlanNonEquiJoinUsesNestedLoop(t *testing.T) {
	sql := `
SELECT u.id, o.order_id
FROM database1.users u
LEFT JOIN database2.orders o ON u.id < o.user_id;
`
	stmt, err := parser.Parse(sql)
	if err != nil {
		t.Fatalf("Parse() error: %v", err)
	}
	vq, err := validator.NewValidator(sampleCatalog()).Validate(context.Background(), stmt)
	if err != nil {
		t.Fatalf("Validate() error: %v", err)
	}
	lp, err := BuildLogicalPlan(vq)
	if err != nil {
		t.Fatalf("BuildLogicalPlan() error: %v", err)
	}
	pp, err := BuildPhysicalPlan(lp)
	if err != nil {
		t.Fatalf("BuildPhysicalPlan() error: %v", err)
	}

	explain := pp.Explain(0)
	if !strings.Contains(explain, "NestedLoopJoin") {
		t.Errorf("expected NestedLoopJoin for non-equi condition, got:\n%s", explain)
	}
}
