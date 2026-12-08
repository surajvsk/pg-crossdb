package validator

import (
	"context"
	"strings"
	"testing"
	"time"

	"github.com/surajvsk/pg-crossdb/internal/catalog"
	"github.com/surajvsk/pg-crossdb/internal/parser"
	"github.com/surajvsk/pg-crossdb/internal/result"
)

func testCatalog() *catalog.Catalog {
	cat := catalog.NewCatalog(nil, nil, time.Minute)
	cat.RegisterStaticTable(&catalog.TableMeta{
		DatabaseAlias: "database1",
		Schema:        "public",
		Name:          "users",
		Columns: []catalog.ColumnMeta{
			{Name: "id", DataType: "bigint", TypeOID: result.OIDInt8},
			{Name: "name", DataType: "character varying(100)", TypeOID: result.OIDVarchar},
			{Name: "email", DataType: "character varying(150)", TypeOID: result.OIDVarchar},
			{Name: "status", DataType: "character varying(20)", TypeOID: result.OIDVarchar},
		},
	})
	cat.RegisterStaticTable(&catalog.TableMeta{
		DatabaseAlias: "database2",
		Schema:        "public",
		Name:          "orders",
		Columns: []catalog.ColumnMeta{
			{Name: "order_id", DataType: "bigint", TypeOID: result.OIDInt8},
			{Name: "user_id", DataType: "bigint", TypeOID: result.OIDInt8},
			{Name: "total_amount", DataType: "numeric(12,2)", TypeOID: result.OIDNumeric},
			{Name: "status", DataType: "character varying(20)", TypeOID: result.OIDVarchar},
		},
	})
	return cat
}

func TestValidateMVPAcceptanceQuery(t *testing.T) {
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
	stmt, err := parser.Parse(sql)
	if err != nil {
		t.Fatalf("Parse() error: %v", err)
	}

	v := NewValidator(testCatalog())
	vq, err := v.Validate(context.Background(), stmt)
	if err != nil {
		t.Fatalf("Validate() error: %v", err)
	}

	if len(vq.OutputColumns) != 5 {
		t.Fatalf("expected 5 output columns, got %d", len(vq.OutputColumns))
	}
	if vq.OutputColumns[0].OutputName != "id" || vq.OutputColumns[4].OutputName != "total_amount" {
		t.Fatalf("unexpected output columns: %+v", vq.OutputColumns)
	}
}

func TestValidateStarExpansion(t *testing.T) {
	stmt, err := parser.Parse(`SELECT * FROM database1.users u JOIN database2.orders o ON u.id = o.user_id`)
	if err != nil {
		t.Fatalf("Parse() error: %v", err)
	}

	vq, err := NewValidator(testCatalog()).Validate(context.Background(), stmt)
	if err != nil {
		t.Fatalf("Validate() error: %v", err)
	}
	if len(vq.OutputColumns) != 8 {
		t.Fatalf("expected 8 expanded columns from *, got %d", len(vq.OutputColumns))
	}
}

func TestValidateErrors(t *testing.T) {
	tests := []struct {
		name    string
		sql     string
		wantSub string
	}{
		{
			name:    "unknown database",
			sql:     "SELECT * FROM database99.users",
			wantSub: "unknown database alias",
		},
		{
			name:    "missing table",
			sql:     "SELECT * FROM database1.nonexistent",
			wantSub: "does not exist",
		},
		{
			name:    "missing column",
			sql:     "SELECT u.ghost FROM database1.users u",
			wantSub: "does not exist",
		},
		{
			name:    "ambiguous unqualified column",
			sql:     "SELECT status FROM database1.users u JOIN database2.orders o ON u.id = o.user_id",
			wantSub: "ambiguous",
		},
		{
			name:    "duplicate table alias",
			sql:     "SELECT u.id FROM database1.users u JOIN database2.orders u ON u.id = u.user_id",
			wantSub: "more than once",
		},
		{
			name:    "type mismatch in join",
			sql:     "SELECT u.id FROM database1.users u JOIN database2.orders o ON u.name = o.user_id",
			wantSub: "incompatible data types",
		},
		{
			name:    "type mismatch in where",
			sql:     "SELECT u.id FROM database1.users u WHERE u.id = 'not_a_number'",
			wantSub: "incompatible data types",
		},
	}

	v := NewValidator(testCatalog())
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			stmt, err := parser.Parse(tc.sql)
			if err != nil {
				t.Fatalf("Parse() error: %v", err)
			}
			_, err = v.Validate(context.Background(), stmt)
			if err == nil {
				t.Fatalf("expected validation error containing %q, got nil", tc.wantSub)
			}
			if !strings.Contains(strings.ToLower(err.Error()), strings.ToLower(tc.wantSub)) {
				t.Errorf("got error %q, want substring %q", err.Error(), tc.wantSub)
			}
		})
	}
}
