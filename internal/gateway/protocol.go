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
// (psql, pgAdmin 4, DBeaver, psycopg3, pgx).
type DefaultHandler struct {
	AliasesProvider func() []string
}

func (h *DefaultHandler) HandleQuery(ctx context.Context, session *Session, rawSQL string) (*result.ResultSet, error) {
	if rs, handled, err := h.TryHandle(ctx, session, rawSQL); handled {
		return rs, err
	}
	return nil, result.FeatureNotSupported(
		fmt.Sprintf("SQL execution engine not enabled for query: %s", strings.TrimSpace(rawSQL)),
	)
}

func defaultShowParam(param string) string {
	switch strings.ToLower(strings.TrimSpace(param)) {
	case "server_version":
		return "16.0"
	case "server_version_num":
		return "160000"
	case "client_encoding", "server_encoding":
		return "UTF8"
	case "transaction_isolation":
		return "read committed"
	case "standard_conforming_strings":
		return "on"
	case "datestyle":
		return "ISO, MDY"
	case "timezone", "time zone":
		return "UTC"
	case "is_superuser":
		return "off"
	case "lc_collate", "lc_ctype":
		return "en_US.UTF-8"
	default:
		return ""
	}
}
