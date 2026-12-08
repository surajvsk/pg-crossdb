package parser

import (
	"strings"
	"testing"
)

func TestParseMVPAcceptanceQuery(t *testing.T) {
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
ORDER BY o.total_amount DESC
LIMIT 10;
`
	stmt, err := Parse(sql)
	if err != nil {
		t.Fatalf("Parse() unexpected error: %v", err)
	}

	if stmt.Explain {
		t.Errorf("expected Explain=false")
	}
	if len(stmt.Targets) != 5 {
		t.Fatalf("expected 5 targets, got %d", len(stmt.Targets))
	}
	if stmt.From.Database != "database1" || stmt.From.Table != "users" || stmt.From.Alias != "u" || stmt.From.Parts != 2 {
		t.Fatalf("unexpected FROM table: %+v", stmt.From)
	}
	if len(stmt.Joins) != 1 {
		t.Fatalf("expected 1 join, got %d", len(stmt.Joins))
	}
	j := stmt.Joins[0]
	if j.Type != JoinInner || j.Table.Database != "database2" || j.Table.Table != "orders" || j.Table.Alias != "o" {
		t.Fatalf("unexpected JOIN: %+v", j)
	}
	if stmt.Where == nil {
		t.Fatalf("expected WHERE expression")
	}
	if len(stmt.OrderBy) != 1 || !stmt.OrderBy[0].Desc {
		t.Fatalf("expected 1 DESC ORDER BY item, got %+v", stmt.OrderBy)
	}
	if stmt.Limit == nil || *stmt.Limit != 10 {
		t.Fatalf("expected LIMIT 10, got %v", stmt.Limit)
	}
}

func TestParseThreePartLeftJoinAndExplain(t *testing.T) {
	sql := `
EXPLAIN SELECT u.*, o.order_id AS oid
FROM database1.public.users u
LEFT JOIN database2.sales.orders o ON u.id = o.user_id
WHERE o.order_id IS NOT NULL AND u.id IN (1, 2, 3);
`
	stmt, err := Parse(sql)
	if err != nil {
		t.Fatalf("Parse() unexpected error: %v", err)
	}

	if !stmt.Explain {
		t.Errorf("expected Explain=true")
	}
	if stmt.From.Database != "database1" || stmt.From.Schema != "public" || stmt.From.Table != "users" || stmt.From.Parts != 3 {
		t.Fatalf("unexpected 3-part FROM: %+v", stmt.From)
	}
	if len(stmt.Joins) != 1 || stmt.Joins[0].Type != JoinLeft || stmt.Joins[0].Table.Schema != "sales" {
		t.Fatalf("unexpected 3-part LEFT JOIN: %+v", stmt.Joins)
	}
	if !stmt.Targets[0].Star || stmt.Targets[0].StarTable != "u" {
		t.Fatalf("expected u.* target, got %+v", stmt.Targets[0])
	}
	if stmt.Targets[1].Alias != "oid" {
		t.Fatalf("expected alias oid, got %q", stmt.Targets[1].Alias)
	}
}

func TestParseRejectsMutatingAndUnsupportedSQL(t *testing.T) {
	tests := []struct {
		name    string
		sql     string
		wantSub string
	}{
		{"insert", "INSERT INTO database1.users VALUES (1, 'a')", "read-only SELECT"},
		{"update", "UPDATE database1.users SET name = 'x'", "read-only SELECT"},
		{"delete", "DELETE FROM database1.users", "read-only SELECT"},
		{"drop", "DROP TABLE database1.users", "read-only SELECT"},
		{"multi-statement", "SELECT * FROM database1.users; DROP TABLE database1.users;", "multiple SQL statements"},
		{"select-into", "SELECT * INTO temp_users FROM database1.users", "SELECT INTO"},
		{"for-update", "SELECT * FROM database1.users FOR UPDATE", "locking clauses"},
		{"right-join", "SELECT * FROM database1.users u RIGHT JOIN database2.orders o ON u.id = o.user_id", "not yet supported"},
		{"syntax-error", "SELECT FROM WHERE", "syntax error"},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			_, err := Parse(tc.sql)
			if err == nil {
				t.Fatalf("expected error for %s, got nil", tc.name)
			}
			if !strings.Contains(strings.ToLower(err.Error()), strings.ToLower(tc.wantSub)) {
				t.Errorf("got error %q, want substring %q", err.Error(), tc.wantSub)
			}
		})
	}
}
