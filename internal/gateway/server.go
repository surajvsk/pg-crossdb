package gateway

import (
	"context"
	"crypto/rand"
	"crypto/tls"
	"encoding/binary"
	"errors"
	"fmt"
	"log/slog"
	"net"
	"sync"
	"sync/atomic"
	"time"

	"github.com/jackc/pgx/v5/pgproto3"
	"github.com/surajvsk/pg-crossdb/config"
	"github.com/surajvsk/pg-crossdb/internal/result"
	"github.com/surajvsk/pg-crossdb/internal/telemetry"
)

// Server is the PostgreSQL wire-protocol TCP gateway.
type Server struct {
	addr         string
	maxConns     int
	queryTimeout time.Duration
	auth         Authenticator
	handler      QueryHandler
	tlsConfig    *tls.Config
	metrics      *telemetry.Metrics
	logger       *slog.Logger

	mu       sync.Mutex
	listener net.Listener
	sem      chan struct{}
	wg       sync.WaitGroup
	nextID   atomic.Uint64

	sessMu   sync.RWMutex
	sessions map[uint32]*Session
}

// Options configures a gateway Server.
type Options struct {
	ServerConfig  config.ServerConfig
	Authenticator Authenticator
	Handler       QueryHandler
	TLSConfig     *tls.Config
	Metrics       *telemetry.Metrics
	Logger        *slog.Logger
}

// NewServer constructs a PostgreSQL gateway Server.
func NewServer(opts Options) *Server {
	auth := opts.Authenticator
	if auth == nil {
		auth = TrustAuthenticator{}
	}
	handler := opts.Handler
	if handler == nil {
		handler = &DefaultHandler{}
	}
	logger := opts.Logger
	if logger == nil {
		logger = slog.Default()
	}
	maxConns := opts.ServerConfig.MaxConnections
	if maxConns <= 0 {
		maxConns = 100
	}

	return &Server{
		addr:         opts.ServerConfig.Address(),
		maxConns:     maxConns,
		queryTimeout: opts.ServerConfig.QueryTimeout,
		auth:         auth,
		handler:      handler,
		tlsConfig:    opts.TLSConfig,
		metrics:      opts.Metrics,
		logger:       logger,
		sem:          make(chan struct{}, maxConns),
		sessions:     make(map[uint32]*Session),
	}
}

// Listen binds the TCP listener so callers can inspect Addr() before Serve().
func (s *Server) Listen() (net.Addr, error) {
	ln, err := net.Listen("tcp", s.addr)
	if err != nil {
		return nil, fmt.Errorf("listen on %s: %w", s.addr, err)
	}
	s.mu.Lock()
	s.listener = ln
	s.mu.Unlock()
	return ln.Addr(), nil
}

// Addr returns the bound network address, or nil if not listening.
func (s *Server) Addr() net.Addr {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.listener == nil {
		return nil
	}
	return s.listener.Addr()
}

// Serve accepts incoming client connections until ctx is canceled or Close is called.
func (s *Server) Serve(ctx context.Context) error {
	s.mu.Lock()
	ln := s.listener
	s.mu.Unlock()

	if ln == nil {
		if _, err := s.Listen(); err != nil {
			return err
		}
		s.mu.Lock()
		ln = s.listener
		s.mu.Unlock()
	}

	s.logger.Info("PostgreSQL gateway listening",
		"address", ln.Addr().String(),
		"max_connections", s.maxConns,
	)

	go func() {
		<-ctx.Done()
		_ = ln.Close()
	}()

	for {
		conn, err := ln.Accept()
		if err != nil {
			if ctx.Err() != nil || errors.Is(err, net.ErrClosed) {
				s.wg.Wait()
				return nil
			}
			s.logger.Warn("accept connection error", "error", err)
			continue
		}

		select {
		case s.sem <- struct{}{}:
			s.wg.Add(1)
			go s.handleConn(ctx, conn)
		default:
			s.logger.Warn("connection limit reached, rejecting client",
				"remote_addr", conn.RemoteAddr().String(),
				"max_connections", s.maxConns,
			)
			_ = result.EncodeError(conn, result.ConnectionLimitError("too many clients connected"))
			_ = conn.Close()
		}
	}
}

func (s *Server) handleConn(ctx context.Context, conn net.Conn) {
	s.metrics.IncActiveConns()
	defer func() {
		s.metrics.DecActiveConns()
		<-s.sem
		s.wg.Done()
	}()

	id := s.nextID.Add(1)
	pid := uint32(id)
	sess := &Session{
		ID:           id,
		BackendPID:   pid,
		SecretKey:    randomUint32(),
		RemoteAddr:   conn.RemoteAddr().String(),
		CreatedAt:    time.Now(),
		conn:         conn,
		backend:      pgproto3.NewBackend(conn, conn),
		auth:         s.auth,
		handler:      s.handler,
		tlsConfig:    s.tlsConfig,
		metrics:      s.metrics,
		cancelFn:     s.CancelQuery,
		queryTimeout: s.queryTimeout,
		logger:       s.logger,
	}

	s.sessMu.Lock()
	s.sessions[pid] = sess
	s.sessMu.Unlock()
	defer func() {
		s.sessMu.Lock()
		delete(s.sessions, pid)
		s.sessMu.Unlock()
	}()

	if err := sess.Serve(ctx); err != nil {
		s.logger.Debug("session closed with error",
			"session_id", id,
			"remote_addr", sess.RemoteAddr,
			"error", err,
		)
	}
}

// CancelQuery cancels the active query running on the session identified by (pid, secretKey).
func (s *Server) CancelQuery(pid, secretKey uint32) bool {
	s.sessMu.RLock()
	sess, ok := s.sessions[pid]
	s.sessMu.RUnlock()
	if !ok || sess.SecretKey != secretKey {
		return false
	}
	return sess.CancelActiveQuery()
}

// Shutdown closes the listener and waits for active sessions to finish or ctx to expire.
func (s *Server) Shutdown(ctx context.Context) error {
	s.mu.Lock()
	ln := s.listener
	s.mu.Unlock()
	if ln != nil {
		_ = ln.Close()
	}

	done := make(chan struct{})
	go func() {
		s.wg.Wait()
		close(done)
	}()

	select {
	case <-done:
		return nil
	case <-ctx.Done():
		return ctx.Err()
	}
}

func randomUint32() uint32 {
	var b [4]byte
	if _, err := rand.Read(b[:]); err != nil {
		return uint32(time.Now().UnixNano())
	}
	return binary.BigEndian.Uint32(b[:])
}
