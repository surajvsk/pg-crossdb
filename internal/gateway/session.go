package gateway

import (
	"context"
	"crypto/tls"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"net"
	"sync"
	"time"

	"github.com/jackc/pgx/v5/pgproto3"
	"github.com/surajvsk/pg-crossdb/internal/result"
	"github.com/surajvsk/pg-crossdb/internal/telemetry"
)

const pgProtocolVersion3 = 196608 // 3.0 (3 << 16)

// Session represents a single connected PostgreSQL client session.
type Session struct {
	ID         uint64
	BackendPID uint32
	SecretKey  uint32
	User       string
	Database   string
	RemoteAddr string
	CreatedAt  time.Time

	conn         net.Conn
	backend      *pgproto3.Backend
	auth         Authenticator
	handler      QueryHandler
	tlsConfig    *tls.Config
	metrics      *telemetry.Metrics
	cancelFn     func(pid, secretKey uint32) bool
	queryTimeout time.Duration
	logger       *slog.Logger

	stmts   map[string]*preparedStmt
	portals map[string]*portal
	extErr  bool

	activeMu     sync.Mutex
	activeCancel context.CancelFunc
}

// CancelActiveQuery cancels any query currently executing on this session.
func (s *Session) CancelActiveQuery() bool {
	s.activeMu.Lock()
	cancel := s.activeCancel
	s.activeMu.Unlock()
	if cancel != nil {
		cancel()
		return true
	}
	return false
}

// Serve runs the PostgreSQL startup handshake and message loop until the client
// disconnects, sends Terminate, or ctx is canceled.
func (s *Session) Serve(ctx context.Context) error {
	defer s.conn.Close()

	done := make(chan struct{})
	defer close(done)
	go func() {
		select {
		case <-ctx.Done():
			_ = s.conn.Close()
		case <-done:
		}
	}()

	startup, err := s.handshake()
	if err != nil {
		if errors.Is(err, io.EOF) || errors.Is(err, net.ErrClosed) {
			return nil
		}
		return err
	}
	if startup == nil {
		// CancelRequest or graceful early close.
		return nil
	}

	s.User = startup.Parameters["user"]
	s.Database = startup.Parameters["database"]
	if s.Database == "" {
		s.Database = s.User
	}

	if err := s.auth.Authenticate(s.backend, s.conn, s.User, s.Database); err != nil {
		s.logger.Warn("client authentication failed",
			"session_id", s.ID,
			"remote_addr", s.RemoteAddr,
			"user", s.User,
			"error", err,
		)
		return err
	}

	if err := s.sendStartupParams(); err != nil {
		return err
	}

	s.logger.Info("client session established",
		"session_id", s.ID,
		"remote_addr", s.RemoteAddr,
		"user", s.User,
		"database", s.Database,
	)

	return s.messageLoop(ctx)
}

func (s *Session) handshake() (*pgproto3.StartupMessage, error) {
	for {
		msg, err := s.backend.ReceiveStartupMessage()
		if err != nil {
			return nil, fmt.Errorf("receive startup message: %w", err)
		}

		switch m := msg.(type) {
		case *pgproto3.SSLRequest:
			if s.tlsConfig != nil {
				if _, err := s.conn.Write([]byte{'S'}); err != nil {
					return nil, fmt.Errorf("accept SSLRequest: %w", err)
				}
				tlsConn := tls.Server(s.conn, s.tlsConfig)
				if err := tlsConn.Handshake(); err != nil {
					return nil, fmt.Errorf("TLS handshake: %w", err)
				}
				s.conn = tlsConn
				s.backend = pgproto3.NewBackend(tlsConn, tlsConn)
				continue
			}
			if _, err := s.conn.Write([]byte{'N'}); err != nil {
				return nil, fmt.Errorf("decline SSLRequest: %w", err)
			}

		case *pgproto3.GSSEncRequest:
			if _, err := s.conn.Write([]byte{'N'}); err != nil {
				return nil, fmt.Errorf("decline GSSEncRequest: %w", err)
			}

		case *pgproto3.CancelRequest:
			canceled := false
			if s.cancelFn != nil {
				canceled = s.cancelFn(m.ProcessID, m.SecretKey)
			}
			s.logger.Debug("processed cancel request",
				"session_id", s.ID,
				"target_pid", m.ProcessID,
				"canceled", canceled,
			)
			return nil, nil

		case *pgproto3.StartupMessage:
			if m.ProtocolVersion != pgProtocolVersion3 {
				pgErr := result.FeatureNotSupported(
					fmt.Sprintf("unsupported protocol version %d", m.ProtocolVersion),
				)
				_ = result.EncodeError(s.conn, pgErr)
				return nil, pgErr
			}
			return m, nil

		default:
			pgErr := result.NewError("08P01", fmt.Sprintf("unexpected startup message type %T", msg))
			_ = result.EncodeError(s.conn, pgErr)
			return nil, pgErr
		}
	}
}

func (s *Session) sendStartupParams() error {
	params := []struct{ name, value string }{
		{"server_version", "16.0"},
		{"server_encoding", "UTF8"},
		{"client_encoding", "UTF8"},
		{"DateStyle", "ISO, MDY"},
		{"TimeZone", "UTC"},
		{"standard_conforming_strings", "on"},
		{"integer_datetimes", "on"},
		{"is_superuser", "off"},
	}

	var buf []byte
	var err error
	for _, p := range params {
		buf, err = (&pgproto3.ParameterStatus{Name: p.name, Value: p.value}).Encode(buf)
		if err != nil {
			return fmt.Errorf("encode ParameterStatus %s: %w", p.name, err)
		}
	}

	buf, err = (&pgproto3.BackendKeyData{
		ProcessID: s.BackendPID,
		SecretKey: s.SecretKey,
	}).Encode(buf)
	if err != nil {
		return fmt.Errorf("encode BackendKeyData: %w", err)
	}

	buf, err = (&pgproto3.ReadyForQuery{TxStatus: 'I'}).Encode(buf)
	if err != nil {
		return fmt.Errorf("encode ReadyForQuery: %w", err)
	}

	_, err = s.conn.Write(buf)
	return err
}

func (s *Session) messageLoop(ctx context.Context) error {
	for {
		msg, err := s.backend.Receive()
		if err != nil {
			if errors.Is(err, io.EOF) || errors.Is(err, net.ErrClosed) || ctx.Err() != nil {
				return nil
			}
			return fmt.Errorf("receive client message: %w", err)
		}

		switch m := msg.(type) {
		case *pgproto3.Query:
			if err := s.handleSimpleQuery(ctx, m.String); err != nil {
				return err
			}

		case *pgproto3.Terminate:
			s.logger.Debug("client terminated session", "session_id", s.ID)
			return nil

		case *pgproto3.Parse:
			if err := s.handleParse(m); err != nil {
				return err
			}

		case *pgproto3.Bind:
			if err := s.handleBind(m); err != nil {
				return err
			}

		case *pgproto3.Describe:
			if err := s.handleDescribe(ctx, m); err != nil {
				return err
			}

		case *pgproto3.Execute:
			if err := s.handleExecute(ctx, m); err != nil {
				return err
			}

		case *pgproto3.Close:
			if err := s.handleClose(m); err != nil {
				return err
			}

		case *pgproto3.Flush:
			// Messages are written immediately to s.conn.

		case *pgproto3.Sync:
			if err := s.handleSync(); err != nil {
				return err
			}

		default:
			pgErr := result.FeatureNotSupported(fmt.Sprintf("unsupported protocol message %T", msg))
			if err := result.EncodeError(s.conn, pgErr); err != nil {
				return err
			}
			if err := result.EncodeReadyForQuery(s.conn, 'I'); err != nil {
				return err
			}
		}
	}
}

func (s *Session) handleSimpleQuery(ctx context.Context, sql string) error {
	s.logger.Debug("received simple query", "session_id", s.ID, "sql", sql)
	rs, err := s.runWithTimeout(ctx, sql)
	if err != nil {
		if encErr := result.EncodeError(s.conn, err); encErr != nil {
			return encErr
		}
		return result.EncodeReadyForQuery(s.conn, 'I')
	}

	if rs == nil {
		if err := result.EncodeEmptyQuery(s.conn); err != nil {
			return err
		}
		return result.EncodeReadyForQuery(s.conn, 'I')
	}

	if err := result.EncodeResultSet(s.conn, rs); err != nil {
		return err
	}
	return result.EncodeReadyForQuery(s.conn, 'I')
}
