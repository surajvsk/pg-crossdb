package executor

import (
	"context"
	"math/big"
	"testing"

	"github.com/jackc/pgx/v5/pgtype"
	"github.com/surajvsk/pg-crossdb/internal/catalog"
	"github.com/surajvsk/pg-crossdb/internal/parser"
	"github.com/surajvsk/pg-crossdb/internal/planner"
	"github.com/surajvsk/pg-crossdb/internal/result"
	"github.com/surajvsk/pg-crossdb/internal/validator"
)

func numericVal(intVal int64, exp int32) pgtype.Numeric {
	return pgtype.Numeric{Int: big.NewInt(intVal), Exp: exp, Valid: true}
}

func usersTestInput() *MemoryScanOperator {
	schema := []planner.ColumnSchema{
		{TableAlias: "u", ColumnName: "id", OutputName: "id", TypeOID: result.OIDInt8},
		{TableAlias: "u", ColumnName: "name", OutputName: "name", TypeOID: result.OIDVarchar},
		{TableAlias: "u", ColumnName: "status", OutputName: "status", TypeOID: result.OIDVarchar},
	}
	rows := []Row{
		{int64(1), "Rahul", "active"},
		{int64(2), "Amit", "active"},
		{int64(3), "Neha", "inactive"},
		{nil, "Ghost", "active"}, // NULL join key must never match
	}
	return NewMemoryScanOperator(schema, rows)
}

func ordersTestInput() *MemoryScanOperator {
	schema := []planner.ColumnSchema{
		{TableAlias: "o", ColumnName: "order_id", OutputName: "order_id", TypeOID: result.OIDInt8},
		{TableAlias: "o", ColumnName: "user_id", OutputName: "user_id", TypeOID: result.OIDInt8},
		{TableAlias: "o", ColumnName: "total_amount", OutputName: "total_amount", TypeOID: result.OIDNumeric},
	}
	rows := []Row{
		{int64(101), int64(1), numericVal(500000, -2)}, // 5000.00
		{int64(102), int64(2), numericVal(250000, -2)}, // 2500.00
		{int64(103), int64(1), numericVal(150000, -2)}, // 1500.00
		{int64(104), nil, numericVal(99900, -2)},       // NULL join key
	}
	return NewMemoryScanOperator(schema, rows)
}

func collectAll(t *testing.T, op Operator) []Row {
	t.Helper()
	ctx := context.Background()
	if err := op.Open(ctx); err != nil {
		t.Fatalf("Open() error: %v", err)
	}
	defer op.Close()

	var out []Row
	for {
		row, ok, err := op.Next(ctx)
		if err != nil {
			t.Fatalf("Next() error: %v", err)
		}
		if !ok {
			break
		}
		out = append(out, row)
	}
	return out
}

func TestHashJoinInnerFilterSortPipeline(t *testing.T) {
	mem := NewMemoryTracker(DefaultMemoryLimitBytes)

	join := NewHashJoinOperator(
		parser.JoinInner,
		usersTestInput(),
		ordersTestInput(),
		parser.ColumnRef{Table: "u", Column: "id"},
		parser.ColumnRef{Table: "o", Column: "user_id"},
		nil,
		mem,
	)

	filter := NewFilterOperator(join, parser.BinaryExpr{
		Op:    "=",
		Left:  parser.ColumnRef{Table: "u", Column: "status"},
		Right: parser.Literal{Kind: parser.LiteralString, Value: "active"},
	})

	sortOp := NewSortOperator(filter, []parser.OrderByItem{
		{Expr: parser.ColumnRef{Table: "o", Column: "total_amount"}, Desc: true},
	}, mem)

	rows := collectAll(t, sortOp)
	if len(rows) != 3 {
		t.Fatalf("expected 3 joined rows, got %d: %+v", len(rows), rows)
	}

	// Expected order by total_amount DESC: 5000.00 (101), 2500.00 (102), 1500.00 (103)
	wantOrderIDs := []int64{101, 102, 103}
	for i, wantID := range wantOrderIDs {
		gotID := rows[i][3].(int64)
		if gotID != wantID {
			t.Errorf("row %d: got order_id %d, want %d", i, gotID, wantID)
		}
	}
}

func TestHashJoinLeftPreservesUnmatchedWithNulls(t *testing.T) {
	mem := NewMemoryTracker(DefaultMemoryLimitBytes)

	join := NewHashJoinOperator(
		parser.JoinLeft,
		usersTestInput(),
		ordersTestInput(),
		parser.ColumnRef{Table: "u", Column: "id"},
		parser.ColumnRef{Table: "o", Column: "user_id"},
		nil,
		mem,
	)

	rows := collectAll(t, join)
	// Rahul (2 orders) + Amit (1 order) + Neha (NULL) + Ghost (NULL) = 5 rows
	if len(rows) != 5 {
		t.Fatalf("expected 5 LEFT JOIN rows, got %d: %+v", len(rows), rows)
	}
	// Neha (index 3) and Ghost (index 4) should have nil order_id
	if rows[3][1] != "Neha" || rows[3][3] != nil {
		t.Errorf("expected Neha with NULL order_id, got %+v", rows[3])
	}
	if rows[4][1] != "Ghost" || rows[4][3] != nil {
		t.Errorf("expected Ghost with NULL order_id, got %+v", rows[4])
	}
}

func TestNestedLoopJoinLeftAndLimit(t *testing.T) {
	mem := NewMemoryTracker(DefaultMemoryLimitBytes)

	nlj := NewNestedLoopJoinOperator(
		parser.JoinLeft,
		usersTestInput(),
		ordersTestInput(),
		parser.BinaryExpr{
			Op:    "=",
			Left:  parser.ColumnRef{Table: "u", Column: "id"},
			Right: parser.ColumnRef{Table: "o", Column: "user_id"},
		},
		mem,
	)

	lim := int64(2)
	off := int64(1)
	limitOp := NewLimitOperator(nlj, &lim, &off)

	rows := collectAll(t, limitOp)
	if len(rows) != 2 {
		t.Fatalf("expected 2 rows after LIMIT 2 OFFSET 1, got %d", len(rows))
	}
}

func TestMemoryLimitEnforcement(t *testing.T) {
	tinyMem := NewMemoryTracker(10) // intentionally tiny limit
	join := NewHashJoinOperator(
		parser.JoinInner,
		usersTestInput(),
		ordersTestInput(),
		parser.ColumnRef{Table: "u", Column: "id"},
		parser.ColumnRef{Table: "o", Column: "user_id"},
		nil,
		tinyMem,
	)

	err := join.Open(context.Background())
	if err == nil {
		t.Fatal("expected out_of_memory error when memory limit is exceeded, got nil")
	}
}

func TestAggregateGroupByHavingAndDistinct(t *testing.T) {
	mem := NewMemoryTracker(DefaultMemoryLimitBytes)

	join := NewHashJoinOperator(
		parser.JoinLeft,
		usersTestInput(),
		ordersTestInput(),
		parser.ColumnRef{Table: "u", Column: "id"},
		parser.ColumnRef{Table: "o", Column: "user_id"},
		nil,
		mem,
	)

	outputs := []validator.BoundColumn{
		{
			OutputName: "id",
			TableAlias: "u",
			Column:     catalog.ColumnMeta{Name: "id", TypeOID: result.OIDInt8},
			Expr:       parser.ColumnRef{Table: "u", Column: "id"},
		},
		{
			OutputName: "name",
			TableAlias: "u",
			Column:     catalog.ColumnMeta{Name: "name", TypeOID: result.OIDVarchar},
			Expr:       parser.ColumnRef{Table: "u", Column: "name"},
		},
		{
			OutputName: "total_orders",
			Column:     catalog.ColumnMeta{Name: "total_orders", TypeOID: result.OIDInt8},
			Expr:       parser.FuncCallExpr{Name: "COUNT", Args: []parser.Expr{parser.ColumnRef{Table: "o", Column: "order_id"}}},
		},
		{
			OutputName: "total_spent",
			Column:     catalog.ColumnMeta{Name: "total_spent", TypeOID: result.OIDNumeric},
			Expr:       parser.FuncCallExpr{Name: "SUM", Args: []parser.Expr{parser.ColumnRef{Table: "o", Column: "total_amount"}}},
		},
	}

	agg := NewAggregateOperator(
		join,
		[]parser.Expr{
			parser.ColumnRef{Table: "u", Column: "id"},
			parser.ColumnRef{Table: "u", Column: "name"},
		},
		outputs,
		parser.BinaryExpr{
			Op:    ">=",
			Left:  parser.FuncCallExpr{Name: "COUNT", Args: []parser.Expr{parser.ColumnRef{Table: "o", Column: "order_id"}}},
			Right: parser.Literal{Kind: parser.LiteralInt, Value: int64(1)},
		},
		mem,
	)

	rows := collectAll(t, agg)
	// Rahul (2 orders, 6500) and Amit (1 order, 2500); Neha & Ghost filtered out by HAVING COUNT >= 1
	if len(rows) != 2 {
		t.Fatalf("expected 2 grouped rows after HAVING, got %d: %+v", len(rows), rows)
	}
	if rows[0][1] != "Rahul" || rows[0][2].(int64) != 2 {
		t.Errorf("unexpected Rahul aggregate row: %+v", rows[0])
	}
	if got := string(result.FormatValue(rows[0][3])); got != "6500" {
		t.Errorf("expected Rahul total_spent=6500, got %q", got)
	}

	// Test DISTINCT over duplicate status values
	dupScan := NewMemoryScanOperator(
		[]planner.ColumnSchema{{TableAlias: "u", ColumnName: "status", OutputName: "status", TypeOID: result.OIDVarchar}},
		[]Row{{"active"}, {"active"}, {"inactive"}, {nil}, {nil}},
	)
	distinctOp := NewDistinctOperator(dupScan, mem)
	dRows := collectAll(t, distinctOp)
	if len(dRows) != 3 {
		t.Fatalf("expected 3 distinct rows (active, inactive, NULL), got %d: %+v", len(dRows), dRows)
	}
}

func TestRemoteScanSemiJoinFilterSQL(t *testing.T) {
	scan1 := NewRemoteScanOperator(nil, &planner.PhysicalRemoteScan{
		RemoteSQL: `SELECT "order_id", "user_id" FROM "public"."orders"`,
	})
	scan1.SetSemiJoinFilter("user_id", []any{int64(1), int64(2)})
	sql1, args1 := scan1.EffectiveSQL()
	want1 := `SELECT "order_id", "user_id" FROM "public"."orders" WHERE "user_id" IN ($1, $2)`
	if sql1 != want1 || len(args1) != 2 {
		t.Fatalf("got (%q, %v), want (%q, 2 args)", sql1, args1, want1)
	}

	scan2 := NewRemoteScanOperator(nil, &planner.PhysicalRemoteScan{
		RemoteSQL:  `SELECT "order_id", "user_id" FROM "public"."orders" WHERE ("total_amount" > $1)`,
		RemoteArgs: []any{int64(100)},
	})
	scan2.SetSemiJoinFilter("user_id", []any{int64(10)})
	sql2, args2 := scan2.EffectiveSQL()
	want2 := `SELECT "order_id", "user_id" FROM "public"."orders" WHERE ("total_amount" > $1) AND "user_id" IN ($2)`
	if sql2 != want2 || len(args2) != 2 {
		t.Fatalf("got (%q, %v), want (%q, 2 args)", sql2, args2, want2)
	}
}
