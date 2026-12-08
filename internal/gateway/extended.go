package gateway

import (
	"context"
	"fmt"
	"regexp"
	"strconv"
	"strings"
	"time"

	"github.com/jackc/pgx/v5/pgproto3"
	"github.com/surajvsk/pg-crossdb/internal/result"
)

type preparedStmt struct {
	name      string
	sql       string
	paramOIDs []uint32
}

type portal struct {
	name     string
	stmtName string
	boundSQL string
	result   *result.ResultSet
	executed bool
}

var paramPlaceholderRe = regexp.MustCompile(`\$(\d+)`)

func (s *Session) initExtendedState() {
	if s.stmts == nil {
		s.stmts = make(map[string]*preparedStmt)
	}
	if s.portals == nil {
		s.portals = make(map[string]*portal)
	}
}

func (s *Session) handleParse(m *pgproto3.Parse) error {
	if s.extErr {
		return nil
	}
	s.initExtendedState()
	s.stmts[m.Name] = &preparedStmt{
		name:      m.Name,
		sql:       m.Query,
		paramOIDs: append([]uint32(nil), m.ParameterOIDs...),
	}
	return writeBackendMessage(s.conn, &pgproto3.ParseComplete{})
}

func (s *Session) handleBind(m *pgproto3.Bind) error {
	if s.extErr {
		return nil
	}
	s.initExtendedState()

	stmt, ok := s.stmts[m.PreparedStatement]
	if !ok {
		s.extErr = true
		return result.EncodeError(s.conn, result.NewError("26000", fmt.Sprintf("prepared statement %q does not exist", m.PreparedStatement)))
	}

	boundSQL, err := bindParameters(stmt.sql, m.Parameters, m.ParameterFormatCodes)
	if err != nil {
		s.extErr = true
		return result.EncodeError(s.conn, err)
	}

	s.portals[m.DestinationPortal] = &portal{
		name:     m.DestinationPortal,
		stmtName: m.PreparedStatement,
		boundSQL: boundSQL,
	}
	return writeBackendMessage(s.conn, &pgproto3.BindComplete{})
}

func (s *Session) handleDescribe(ctx context.Context, m *pgproto3.Describe) error {
	if s.extErr {
		return nil
	}
	s.initExtendedState()

	switch m.ObjectType {
	case 'S':
		stmt, ok := s.stmts[m.Name]
		if !ok {
			s.extErr = true
			return result.EncodeError(s.conn, result.NewError("26000", fmt.Sprintf("prepared statement %q does not exist", m.Name)))
		}
		paramCount := maxPlaceholderIndex(stmt.sql)
		oids := make([]uint32, paramCount)
		for i := 0; i < paramCount; i++ {
			if i < len(stmt.paramOIDs) && stmt.paramOIDs[i] != 0 {
				oids[i] = stmt.paramOIDs[i]
			} else {
				oids[i] = result.OIDText
			}
		}
		if err := writeBackendMessage(s.conn, &pgproto3.ParameterDescription{ParameterOIDs: oids}); err != nil {
			return err
		}
		// If the statement has no placeholders, execute to obtain accurate RowDescription.
		if paramCount == 0 {
			rs, err := s.runWithTimeout(ctx, stmt.sql)
			if err != nil {
				s.extErr = true
				return result.EncodeError(s.conn, err)
			}
			if rs == nil {
				return result.EncodeRowDescription(s.conn, nil)
			}
			return result.EncodeRowDescription(s.conn, rs.Columns)
		}
		return result.EncodeRowDescription(s.conn, nil)

	case 'P':
		p, ok := s.portals[m.Name]
		if !ok {
			s.extErr = true
			return result.EncodeError(s.conn, result.NewError("34000", fmt.Sprintf("portal %q does not exist", m.Name)))
		}
		if !p.executed {
			rs, err := s.runWithTimeout(ctx, p.boundSQL)
			if err != nil {
				s.extErr = true
				return result.EncodeError(s.conn, err)
			}
			p.result = rs
			p.executed = true
		}
		if p.result == nil {
			return result.EncodeRowDescription(s.conn, nil)
		}
		return result.EncodeRowDescription(s.conn, p.result.Columns)

	default:
		s.extErr = true
		return result.EncodeError(s.conn, result.SyntaxError(fmt.Sprintf("invalid Describe object type %q", m.ObjectType)))
	}
}

func (s *Session) handleExecute(ctx context.Context, m *pgproto3.Execute) error {
	if s.extErr {
		return nil
	}
	s.initExtendedState()

	p, ok := s.portals[m.Portal]
	if !ok {
		s.extErr = true
		return result.EncodeError(s.conn, result.NewError("34000", fmt.Sprintf("portal %q does not exist", m.Portal)))
	}

	if !p.executed {
		rs, err := s.runWithTimeout(ctx, p.boundSQL)
		if err != nil {
			s.extErr = true
			return result.EncodeError(s.conn, err)
		}
		p.result = rs
		p.executed = true
	}

	return result.EncodeDataRowsAndComplete(s.conn, p.result)
}

func (s *Session) handleClose(m *pgproto3.Close) error {
	if s.extErr {
		return nil
	}
	s.initExtendedState()

	switch m.ObjectType {
	case 'S':
		delete(s.stmts, m.Name)
	case 'P':
		delete(s.portals, m.Name)
	}
	return writeBackendMessage(s.conn, &pgproto3.CloseComplete{})
}

func (s *Session) handleSync() error {
	s.extErr = false
	return result.EncodeReadyForQuery(s.conn, 'I')
}

func (s *Session) runWithTimeout(ctx context.Context, sql string) (*result.ResultSet, error) {
	var (
		qCtx   context.Context
		cancel context.CancelFunc
	)
	if s.queryTimeout > 0 {
		qCtx, cancel = context.WithTimeout(ctx, s.queryTimeout)
	} else {
		qCtx, cancel = context.WithCancel(ctx)
	}

	s.activeMu.Lock()
	s.activeCancel = cancel
	s.activeMu.Unlock()
	defer func() {
		s.activeMu.Lock()
		s.activeCancel = nil
		s.activeMu.Unlock()
		cancel()
	}()

	start := time.Now()
	rs, err := s.handler.HandleQuery(qCtx, s, sql)
	if err != nil {
		if qCtx.Err() == context.DeadlineExceeded {
			err = result.QueryCanceledError(fmt.Sprintf("query exceeded timeout of %s", s.queryTimeout))
		} else if qCtx.Err() == context.Canceled {
			err = result.QueryCanceledError("canceling statement due to user request")
		}
	}
	s.metrics.ObserveQuery(time.Since(start), err)
	return rs, err
}

func maxPlaceholderIndex(sql string) int {
	matches := paramPlaceholderRe.FindAllStringSubmatch(sql, -1)
	maxIdx := 0
	for _, m := range matches {
		if n, err := strconv.Atoi(m[1]); err == nil && n > maxIdx {
			maxIdx = n
		}
	}
	return maxIdx
}

func bindParameters(sql string, params [][]byte, formatCodes []int16) (string, error) {
	if len(params) == 0 {
		return sql, nil
	}

	var bindErr error
	out := paramPlaceholderRe.ReplaceAllStringFunc(sql, func(match string) string {
		if bindErr != nil {
			return match
		}
		idx, err := strconv.Atoi(match[1:])
		if err != nil || idx < 1 || idx > len(params) {
			bindErr = result.NewError("08P01", fmt.Sprintf("missing bind parameter %s", match))
			return match
		}
		raw := params[idx-1]
		if raw == nil {
			return "NULL"
		}
		// Reject binary-encoded parameters cleanly until binary decoding is added.
		if len(formatCodes) == 1 && formatCodes[0] == 1 || (len(formatCodes) >= idx && formatCodes[idx-1] == 1) {
			bindErr = result.FeatureNotSupported("binary bind parameters are not yet supported; use text parameter format")
			return match
		}

		val := string(raw)
		if isPlainNumberOrBool(val) {
			return val
		}
		return "'" + strings.ReplaceAll(val, "'", "''") + "'"
	})

	if bindErr != nil {
		return "", bindErr
	}
	return out, nil
}

func isPlainNumberOrBool(s string) bool {
	if s == "true" || s == "false" {
		return true
	}
	if _, err := strconv.ParseInt(s, 10, 64); err == nil {
		return true
	}
	if _, err := strconv.ParseFloat(s, 64); err == nil {
		return true
	}
	return false
}
