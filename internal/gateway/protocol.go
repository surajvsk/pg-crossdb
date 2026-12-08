package gateway

import (
	"context"
	"fmt"
	"strings"

	"github.com/surajvsk/pg-crossdb/internal/result"
)

// QueryHandler executes a SQL string received from a client session.
type QueryHandler interface {
	HandleQuery(ctx context.Context, session *Session, sql string) (*result.ResultSet, error)
}

// DefaultHandler handles built-in PostgreSQL client compatibility queries
// (e.g. SELECT 1, SELECT version(), SHOW, SET, SHOW DATABASES) until the full
// SQL parser/executor pipeline is wired in Phases 3-4.
type DefaultHandler struct {
	AliasesProvider func() []string
}

func (h *DefaultHandler) HandleQuery(ctx context.Context, session *Session, rawSQL string) (*result.ResultSet, error) {
	if err := ctx.Err(); err != nil {
		return nil, result.QueryCanceledError("query canceled or timed out")
	}

	trimmed := strings.TrimSpace(rawSQL)
	trimmed = strings.TrimRight(trimmed, "; \t\r\n")
	if trimmed == "" {
		return nil, nil
	}

	upper := strings.ToUpper(trimmed)

	switch {
	case upper == "SELECT 1":
		return &result.ResultSet{
			Columns:    []result.Column{{Name: "?column?", TypeOID: result.OIDInt4}},
			Rows:       [][]any{{int32(1)}},
			CommandTag: "SELECT 1",
		}, nil

	case upper == "SELECT VERSION()":
		return &result.ResultSet{
			Columns:    []result.Column{{Name: "version", TypeOID: result.OIDText}},
			Rows:       [][]any{{"PostgreSQL 16.0 (PG CrossDB v0.1.0-dev)"}},
			CommandTag: "SELECT 1",
		}, nil

	case upper == "SELECT CURRENT_DATABASE()":
		db := "crossdb"
		if session != nil && session.Database != "" {
			db = session.Database
		}
		return &result.ResultSet{
			Columns:    []result.Column{{Name: "current_database", TypeOID: result.OIDText}},
			Rows:       [][]any{{db}},
			CommandTag: "SELECT 1",
		}, nil

	case upper == "SELECT CURRENT_USER":
		user := "crossdb"
		if session != nil && session.User != "" {
			user = session.User
		}
		return &result.ResultSet{
			Columns:    []result.Column{{Name: "current_user", TypeOID: result.OIDText}},
			Rows:       [][]any{{user}},
			CommandTag: "SELECT 1",
		}, nil

	case upper == "SHOW DATABASES":
		var aliases []string
		if h.AliasesProvider != nil {
			aliases = h.AliasesProvider()
		}
		rows := make([][]any, len(aliases))
		for i, a := range aliases {
			rows[i] = []any{a}
		}
		return &result.ResultSet{
			Columns:    []result.Column{{Name: "database_alias", TypeOID: result.OIDText}},
			Rows:       rows,
			CommandTag: fmt.Sprintf("SELECT %d", len(rows)),
		}, nil

	case strings.HasPrefix(upper, "SET "):
		return &result.ResultSet{
			CommandTag: "SET",
		}, nil

	case strings.HasPrefix(upper, "SHOW "):
		param := strings.TrimSpace(trimmed[5:])
		val := defaultShowParam(param)
		return &result.ResultSet{
			Columns:    []result.Column{{Name: strings.ToLower(param), TypeOID: result.OIDText}},
			Rows:       [][]any{{val}},
			CommandTag: "SHOW",
		}, nil

	default:
		return nil, result.FeatureNotSupported(
			fmt.Sprintf("SQL execution engine not yet enabled for query: %s (planned for Phases 3-4)", trimmed),
		)
	}
}

func defaultShowParam(param string) string {
	switch strings.ToLower(strings.TrimSpace(param)) {
	case "server_version":
		return "16.0 (PG CrossDB)"
	case "client_encoding", "server_encoding":
		return "UTF8"
	case "transaction_isolation":
		return "read committed"
	case "standard_conforming_strings":
		return "on"
	case "timezone", "time zone":
		return "UTC"
	default:
		return ""
	}
}
