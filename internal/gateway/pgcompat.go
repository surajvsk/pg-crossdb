package gateway

import (
	"context"
	"fmt"
	"strings"

	"github.com/surajvsk/pg-crossdb/internal/result"
)

// TryHandle checks whether rawSQL is a PostgreSQL client compatibility/introspection query
// (used by psql, pgAdmin 4, DBeaver, psycopg3, and pgx). If handled is true, the caller
// should return (rs, err) directly without invoking the cross-database SQL engine.
func (h *DefaultHandler) TryHandle(ctx context.Context, session *Session, rawSQL string) (*result.ResultSet, bool, error) {
	if err := ctx.Err(); err != nil {
		return nil, true, result.QueryCanceledError("query canceled or timed out")
	}

	trimmed := strings.TrimSpace(rawSQL)
	trimmed = strings.TrimRight(trimmed, "; \t\r\n")
	if trimmed == "" {
		return nil, true, nil
	}

	normalized := collapseWhitespace(trimmed)
	upper := strings.ToUpper(normalized)

	// 1. Session / transaction control statements (sent by pgAdmin 4, psycopg3, DBeaver)
	switch {
	case strings.HasPrefix(upper, "SET "):
		return &result.ResultSet{CommandTag: "SET"}, true, nil
	case upper == "BEGIN" || strings.HasPrefix(upper, "BEGIN ") || strings.HasPrefix(upper, "START TRANSACTION"):
		return &result.ResultSet{CommandTag: "BEGIN"}, true, nil
	case upper == "COMMIT" || upper == "END" || strings.HasPrefix(upper, "COMMIT "):
		return &result.ResultSet{CommandTag: "COMMIT"}, true, nil
	case upper == "ROLLBACK" || strings.HasPrefix(upper, "ROLLBACK "):
		return &result.ResultSet{CommandTag: "ROLLBACK"}, true, nil
	case strings.HasPrefix(upper, "RESET "):
		return &result.ResultSet{CommandTag: "RESET"}, true, nil
	case strings.HasPrefix(upper, "DEALLOCATE "):
		return &result.ResultSet{CommandTag: "DEALLOCATE"}, true, nil
	case strings.HasPrefix(upper, "DISCARD "):
		return &result.ResultSet{CommandTag: "DISCARD"}, true, nil
	}

	// 2. SHOW commands
	if upper == "SHOW DATABASES" {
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
		}, true, nil
	}
	if strings.HasPrefix(upper, "SHOW ") {
		param := strings.TrimSpace(normalized[5:])
		val := defaultShowParam(param)
		return &result.ResultSet{
			Columns:    []result.Column{{Name: strings.ToLower(param), TypeOID: result.OIDText}},
			Rows:       [][]any{{val}},
			CommandTag: "SHOW",
		}, true, nil
	}

	// 3. Built-in scalar SELECT probes
	user := "crossdb"
	db := "crossdb"
	var pid int32 = 1
	if session != nil {
		if session.User != "" {
			user = session.User
		}
		if session.Database != "" {
			db = session.Database
		}
		if session.BackendPID != 0 {
			pid = int32(session.BackendPID)
		}
	}

	switch {
	case upper == "SELECT 1":
		return &result.ResultSet{
			Columns:    []result.Column{{Name: "?column?", TypeOID: result.OIDInt4}},
			Rows:       [][]any{{int32(1)}},
			CommandTag: "SELECT 1",
		}, true, nil

	case upper == "SELECT VERSION()" || strings.HasPrefix(upper, "SELECT VERSION() AS "):
		return &result.ResultSet{
			Columns:    []result.Column{{Name: "version", TypeOID: result.OIDText}},
			Rows:       [][]any{{"PostgreSQL 16.0 (PG CrossDB v0.1.0)"}},
			CommandTag: "SELECT 1",
		}, true, nil

	case upper == "SELECT CURRENT_DATABASE()" || strings.HasPrefix(upper, "SELECT CURRENT_DATABASE() AS "):
		return &result.ResultSet{
			Columns:    []result.Column{{Name: "current_database", TypeOID: result.OIDText}},
			Rows:       [][]any{{db}},
			CommandTag: "SELECT 1",
		}, true, nil

	case upper == "SELECT CURRENT_USER" || upper == "SELECT USER":
		return &result.ResultSet{
			Columns:    []result.Column{{Name: "current_user", TypeOID: result.OIDText}},
			Rows:       [][]any{{user}},
			CommandTag: "SELECT 1",
		}, true, nil

	case upper == "SELECT CURRENT_SCHEMA()" || upper == "SELECT CURRENT_SCHEMA":
		return &result.ResultSet{
			Columns:    []result.Column{{Name: "current_schema", TypeOID: result.OIDText}},
			Rows:       [][]any{{"public"}},
			CommandTag: "SELECT 1",
		}, true, nil

	case upper == "SELECT PG_BACKEND_PID()":
		return &result.ResultSet{
			Columns:    []result.Column{{Name: "pg_backend_pid", TypeOID: result.OIDInt4}},
			Rows:       [][]any{{pid}},
			CommandTag: "SELECT 1",
		}, true, nil

	case upper == "SELECT PG_IS_IN_RECOVERY()":
		return &result.ResultSet{
			Columns:    []result.Column{{Name: "pg_is_in_recovery", TypeOID: result.OIDBool}},
			Rows:       [][]any{{false}},
			CommandTag: "SELECT 1",
		}, true, nil

	case strings.HasPrefix(upper, "SELECT CURRENT_SETTING(") && !strings.Contains(upper, " FROM "):
		setting := extractSingleQuotedArg(normalized)
		val := defaultShowParam(setting)
		return &result.ResultSet{
			Columns:    []result.Column{{Name: "current_setting", TypeOID: result.OIDText}},
			Rows:       [][]any{{val}},
			CommandTag: "SELECT 1",
		}, true, nil
	}

	// 4. pgAdmin 4 / DBeaver pg_catalog introspection queries
	if strings.Contains(upper, "PG_REPLICATION_SLOTS") || (strings.Contains(upper, "PG_EXTENSION") && strings.Contains(upper, "AS TYPE")) {
		return &result.ResultSet{
			Columns:    []result.Column{{Name: "type", TypeOID: result.OIDText}},
			Rows:       [][]any{{nil}},
			CommandTag: "SELECT 1",
		}, true, nil
	}
	if strings.Contains(upper, "PG_ROLES") || strings.Contains(upper, "PG_USER") {
		return handlePgRolesQuery(upper, user), true, nil
	}
	if strings.Contains(upper, "PG_DATABASE") {
		return handlePgDatabaseQuery(db, user), true, nil
	}
	if strings.Contains(upper, "PG_SETTINGS") {
		return handlePgSettingsQuery(upper), true, nil
	}
	if strings.Contains(upper, "PG_IS_IN_RECOVERY") {
		return &result.ResultSet{
			Columns: []result.Column{
				{Name: "inrecovery", TypeOID: result.OIDBool},
				{Name: "isreplaypaused", TypeOID: result.OIDBool},
			},
			Rows:       [][]any{{false, false}},
			CommandTag: "SELECT 1",
		}, true, nil
	}
	if strings.Contains(upper, "PG_CATALOG.") || strings.Contains(upper, "INFORMATION_SCHEMA.") {
		if strings.Contains(upper, "COUNT(") {
			return &result.ResultSet{
				Columns:    []result.Column{{Name: "count", TypeOID: result.OIDInt8}},
				Rows:       [][]any{{int64(0)}},
				CommandTag: "SELECT 1",
			}, true, nil
		}
		if session != nil && session.logger != nil {
			session.logger.Info("pg_catalog fallback query", "sql", normalized)
		}
		return &result.ResultSet{
			Columns:    []result.Column{{Name: "oid", TypeOID: result.OIDInt4}},
			Rows:       nil,
			CommandTag: "SELECT 0",
		}, true, nil
	}

	return nil, false, nil
}

// handlePgRolesQuery responds to pgAdmin 4's startup user_info query:
//
//	SELECT oid as id, rolname as name, rolsuper as is_superuser,
//	       rolcreaterole as can_create_role, rolcreatedb as can_create_db,
//	       rolcanlogin as can_login
//	FROM pg_catalog.pg_roles WHERE rolname = current_user
func handlePgRolesQuery(upperSQL, user string) *result.ResultSet {
	if strings.Contains(upperSQL, "IS_SUPERUSER") || strings.Contains(upperSQL, "CAN_CREATE_ROLE") {
		return &result.ResultSet{
			Columns: []result.Column{
				{Name: "id", TypeOID: result.OIDInt4},
				{Name: "name", TypeOID: result.OIDText},
				{Name: "is_superuser", TypeOID: result.OIDBool},
				{Name: "can_create_role", TypeOID: result.OIDBool},
				{Name: "can_create_db", TypeOID: result.OIDBool},
				{Name: "can_login", TypeOID: result.OIDBool},
			},
			Rows: [][]any{
				{int32(10), user, false, false, false, true},
			},
			CommandTag: "SELECT 1",
		}
	}

	return &result.ResultSet{
		Columns: []result.Column{
			{Name: "oid", TypeOID: result.OIDInt4},
			{Name: "rolname", TypeOID: result.OIDText},
			{Name: "rolsuper", TypeOID: result.OIDBool},
			{Name: "rolcreaterole", TypeOID: result.OIDBool},
			{Name: "rolcreatedb", TypeOID: result.OIDBool},
			{Name: "rolcanlogin", TypeOID: result.OIDBool},
		},
		Rows: [][]any{
			{int32(10), user, false, false, false, true},
		},
		CommandTag: "SELECT 1",
	}
}

func handlePgDatabaseQuery(db, user string) *result.ResultSet {
	return &result.ResultSet{
		Columns: []result.Column{
			{Name: "did", TypeOID: result.OIDInt4},
			{Name: "oid", TypeOID: result.OIDInt4},
			{Name: "name", TypeOID: result.OIDText},
			{Name: "datname", TypeOID: result.OIDText},
			{Name: "datallowconn", TypeOID: result.OIDBool},
			{Name: "allowconn", TypeOID: result.OIDBool},
			{Name: "canconnect", TypeOID: result.OIDBool},
			{Name: "serverencoding", TypeOID: result.OIDText},
			{Name: "cancreate", TypeOID: result.OIDBool},
			{Name: "has_update_priv", TypeOID: result.OIDBool},
			{Name: "spcname", TypeOID: result.OIDText},
			{Name: "is_template", TypeOID: result.OIDBool},
			{Name: "datistemplate", TypeOID: result.OIDBool},
			{Name: "datowner", TypeOID: result.OIDText},
			{Name: "datcollate", TypeOID: result.OIDText},
			{Name: "datctype", TypeOID: result.OIDText},
			{Name: "datlastsysoid", TypeOID: result.OIDInt4},
			{Name: "description", TypeOID: result.OIDText},
		},
		Rows: [][]any{
			{int32(16384), int32(16384), db, db, true, true, true, "UTF8", false, false, "pg_default", false, false, user, "en_US.UTF-8", "en_US.UTF-8", int32(16383), "PG CrossDB Virtual Gateway"},
		},
		CommandTag: "SELECT 1",
	}
}

func handlePgSettingsQuery(upperSQL string) *result.ResultSet {
	if strings.Contains(upperSQL, "SERVER_VERSION_NUM") {
		return &result.ResultSet{
			Columns:    []result.Column{{Name: "setting", TypeOID: result.OIDText}},
			Rows:       [][]any{{"160000"}},
			CommandTag: "SELECT 1",
		}
	}
	return &result.ResultSet{
		Columns: []result.Column{
			{Name: "name", TypeOID: result.OIDText},
			{Name: "setting", TypeOID: result.OIDText},
		},
		Rows: [][]any{
			{"server_version", "16.0"},
			{"server_version_num", "160000"},
			{"server_encoding", "UTF8"},
		},
		CommandTag: "SELECT 3",
	}
}

func collapseWhitespace(s string) string {
	return strings.Join(strings.Fields(s), " ")
}

func extractSingleQuotedArg(s string) string {
	start := strings.IndexByte(s, '\'')
	if start < 0 {
		return ""
	}
	rest := s[start+1:]
	end := strings.IndexByte(rest, '\'')
	if end < 0 {
		return ""
	}
	return rest[:end]
}
