package planner

import (
	"fmt"
	"strings"

	"github.com/surajvsk/pg-crossdb/internal/result"
)

// FormatExplain converts a PhysicalPlan into a PostgreSQL EXPLAIN ResultSet.
func FormatExplain(plan PhysicalPlan) *result.ResultSet {
	lines := strings.Split(plan.Explain(0), "\n")
	rows := make([][]any, len(lines))
	for i, line := range lines {
		rows[i] = []any{line}
	}
	return &result.ResultSet{
		Columns:    []result.Column{{Name: "QUERY PLAN", TypeOID: result.OIDText}},
		Rows:       rows,
		CommandTag: fmt.Sprintf("EXPLAIN %d", len(rows)),
	}
}
