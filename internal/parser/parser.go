package parser

import (
	"fmt"
	"strings"

	pg_query "github.com/pganalyze/pg_query_go/v6"
	"github.com/surajvsk/pg-crossdb/internal/result"
	wasipgquery "github.com/wasilibs/go-pgquery"
)

// Parse parses a single read-only SQL statement (SELECT or EXPLAIN SELECT)
// into PG CrossDB's AST representation. Mutating statements (INSERT/UPDATE/DELETE/DDL)
// and multi-statement batches are rejected at the AST level.
func Parse(sql string) (*SelectStatement, error) {
	trimmed := strings.TrimSpace(sql)
	if trimmed == "" {
		return nil, result.SyntaxError("empty SQL query")
	}

	tree, err := wasipgquery.Parse(trimmed)
	if err != nil {
		return nil, result.SyntaxError(fmt.Sprintf("SQL syntax error: %v", err))
	}

	if len(tree.Stmts) == 0 {
		return nil, result.SyntaxError("empty SQL query")
	}
	if len(tree.Stmts) > 1 {
		return nil, result.FeatureNotSupported("multiple SQL statements in a single query are not supported")
	}

	raw := tree.Stmts[0].Stmt
	if raw == nil {
		return nil, result.SyntaxError("empty SQL statement")
	}

	switch s := raw.Node.(type) {
	case *pg_query.Node_SelectStmt:
		return extractSelect(s.SelectStmt, false)

	case *pg_query.Node_ExplainStmt:
		if s.ExplainStmt.Query == nil {
			return nil, result.SyntaxError("EXPLAIN requires a query")
		}
		innerSel := s.ExplainStmt.Query.GetSelectStmt()
		if innerSel == nil {
			return nil, result.FeatureNotSupported("EXPLAIN is only supported for SELECT statements")
		}
		return extractSelect(innerSel, true)

	default:
		return nil, result.FeatureNotSupported(
			fmt.Sprintf("only read-only SELECT statements are supported (received %T)", raw.Node),
		)
	}
}
