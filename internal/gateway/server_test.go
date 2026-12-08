package gateway

import (
	"context"
	"crypto/ecdsa"
	"crypto/elliptic"
	"crypto/rand"
	"crypto/tls"
	"crypto/x509"
	"crypto/x509/pkix"
	"fmt"
	"io"
	"math/big"
	"net"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgproto3"
	"github.com/surajvsk/pg-crossdb/config"
	"github.com/surajvsk/pg-crossdb/internal/result"
	"github.com/surajvsk/pg-crossdb/internal/telemetry"
)

func startTestServer(t *testing.T, auth Authenticator, maxConns int) (string, func()) {
	t.Helper()

	srv := NewServer(Options{
		ServerConfig: config.ServerConfig{
			Host:           "127.0.0.1",
			Port:           0, // OS-assigned ephemeral port
			MaxConnections: maxConns,
			QueryTimeout:   5 * time.Second,
		},
		Authenticator: auth,
		Handler: &DefaultHandler{
			AliasesProvider: func() []string {
				return []string{"database1", "database2"}
			},
		},
		Logger: telemetry.NewLogger("error", io.Discard),
	})

	addr, err := srv.Listen()
	if err != nil {
		t.Fatalf("Listen() error: %v", err)
	}

	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan struct{})
	go func() {
		defer close(done)
		_ = srv.Serve(ctx)
	}()

	cleanup := func() {
		cancel()
		shutdownCtx, shutdownCancel := context.WithTimeout(context.Background(), 3*time.Second)
		defer shutdownCancel()
		_ = srv.Shutdown(shutdownCtx)
		<-done
	}

	return addr.String(), cleanup
}

func connectPgxSimple(ctx context.Context, addr, user, password string) (*pgx.Conn, error) {
	host, port, err := net.SplitHostPort(addr)
	if err != nil {
		return nil, err
	}
	dsn := fmt.Sprintf("postgres://%s:%s@%s:%s/crossdb?sslmode=prefer", user, password, host, port)
	cfg, err := pgx.ParseConfig(dsn)
	if err != nil {
		return nil, err
	}
	cfg.DefaultQueryExecMode = pgx.QueryExecModeSimpleProtocol
	return pgx.ConnectConfig(ctx, cfg)
}

func TestGatewayPgxSimpleQueries(t *testing.T) {
	addr, cleanup := startTestServer(t, TrustAuthenticator{}, 10)
	defer cleanup()

	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()

	// Note: sslmode=prefer exercises SSLRequest decline ('N') followed by StartupMessage.
	conn, err := connectPgxSimple(ctx, addr, "crossdb", "")
	if err != nil {
		t.Fatalf("pgx connect failed: %v", err)
	}
	defer conn.Close(ctx)

	// 1. SELECT 1
	var one int32
	if err := conn.QueryRow(ctx, "SELECT 1").Scan(&one); err != nil {
		t.Fatalf("SELECT 1 failed: %v", err)
	}
	if one != 1 {
		t.Fatalf("got %d, want 1", one)
	}

	// 2. SELECT version()
	var version string
	if err := conn.QueryRow(ctx, "SELECT version()").Scan(&version); err != nil {
		t.Fatalf("SELECT version() failed: %v", err)
	}
	if !strings.Contains(version, "PG CrossDB") {
		t.Fatalf("unexpected version string: %q", version)
	}

	// 3. SHOW DATABASES
	rows, err := conn.Query(ctx, "SHOW DATABASES")
	if err != nil {
		t.Fatalf("SHOW DATABASES failed: %v", err)
	}
	defer rows.Close()

	var aliases []string
	for rows.Next() {
		var alias string
		if err := rows.Scan(&alias); err != nil {
			t.Fatalf("scan alias: %v", err)
		}
		aliases = append(aliases, alias)
	}
	if len(aliases) != 2 || aliases[0] != "database1" || aliases[1] != "database2" {
		t.Fatalf("unexpected aliases: %v", aliases)
	}

	// 4. Unsupported SQL returns proper PG error and session remains usable
	_, err = conn.Exec(ctx, "SELECT * FROM database1.users")
	if err == nil {
		t.Fatal("expected error for Phase 3/4 query, got nil")
	}

	// Session must stay healthy after an error
	if err := conn.QueryRow(ctx, "SELECT 1").Scan(&one); err != nil {
		t.Fatalf("session broken after error: %v", err)
	}
}

func TestGatewayPasswordAuth(t *testing.T) {
	auth := PasswordAuthenticator{Username: "crossdb", Password: "secret-password"}
	addr, cleanup := startTestServer(t, auth, 10)
	defer cleanup()

	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()

	// Wrong password must fail
	if _, err := connectPgxSimple(ctx, addr, "crossdb", "wrong-password"); err == nil {
		t.Fatal("expected auth failure for wrong password, got nil")
	}

	// Correct password must succeed
	conn, err := connectPgxSimple(ctx, addr, "crossdb", "secret-password")
	if err != nil {
		t.Fatalf("expected auth success, got: %v", err)
	}
	defer conn.Close(ctx)

	var one int32
	if err := conn.QueryRow(ctx, "SELECT 1").Scan(&one); err != nil {
		t.Fatalf("SELECT 1 after password auth failed: %v", err)
	}
}

func TestGatewayMaxConnectionsLimit(t *testing.T) {
	addr, cleanup := startTestServer(t, TrustAuthenticator{}, 1)
	defer cleanup()

	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()

	host, port, _ := net.SplitHostPort(addr)
	cfg, err := pgx.ParseConfig(fmt.Sprintf("postgres://crossdb@%s:%s/crossdb?sslmode=disable", host, port))
	if err != nil {
		t.Fatalf("ParseConfig: %v", err)
	}
	cfg.DefaultQueryExecMode = pgx.QueryExecModeSimpleProtocol

	conn1, err := pgx.ConnectConfig(ctx, cfg)
	if err != nil {
		t.Fatalf("first connection failed: %v", err)
	}
	defer conn1.Close(ctx)

	// Second concurrent connection should be rejected with max_connections=1
	if _, err := pgx.ConnectConfig(ctx, cfg); err == nil {
		t.Fatal("expected second connection to be rejected when max_connections=1")
	}
}

func TestGatewayPgxExtendedQueryProtocol(t *testing.T) {
	addr, cleanup := startTestServer(t, TrustAuthenticator{}, 10)
	defer cleanup()

	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()

	host, port, err := net.SplitHostPort(addr)
	if err != nil {
		t.Fatalf("SplitHostPort: %v", err)
	}
	// Default pgx.Connect uses PostgreSQL Extended Query protocol (Parse/Bind/Describe/Execute/Sync).
	dsn := fmt.Sprintf("postgres://crossdb@%s:%s/crossdb?sslmode=prefer", host, port)
	conn, err := pgx.Connect(ctx, dsn)
	if err != nil {
		t.Fatalf("pgx default extended-protocol connect failed: %v", err)
	}
	defer conn.Close(ctx)

	var one int32
	if err := conn.QueryRow(ctx, "SELECT 1").Scan(&one); err != nil {
		t.Fatalf("extended SELECT 1 failed: %v", err)
	}
	if one != 1 {
		t.Fatalf("got %d, want 1", one)
	}

	var version string
	if err := conn.QueryRow(ctx, "SELECT version()").Scan(&version); err != nil {
		t.Fatalf("extended SELECT version() failed: %v", err)
	}
	if !strings.Contains(version, "PG CrossDB") {
		t.Fatalf("unexpected version: %q", version)
	}
}

func selfSignedTLSConfig(t *testing.T) *tls.Config {
	t.Helper()
	priv, err := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	if err != nil {
		t.Fatalf("generate key: %v", err)
	}
	tmpl := x509.Certificate{
		SerialNumber: big.NewInt(1),
		Subject:      pkix.Name{CommonName: "127.0.0.1"},
		NotBefore:    time.Now().Add(-time.Hour),
		NotAfter:     time.Now().Add(time.Hour),
		KeyUsage:     x509.KeyUsageKeyEncipherment | x509.KeyUsageDigitalSignature,
		ExtKeyUsage:  []x509.ExtKeyUsage{x509.ExtKeyUsageServerAuth},
		IPAddresses:  []net.IP{net.ParseIP("127.0.0.1")},
	}
	der, err := x509.CreateCertificate(rand.Reader, &tmpl, &tmpl, &priv.PublicKey, priv)
	if err != nil {
		t.Fatalf("create cert: %v", err)
	}
	return &tls.Config{
		Certificates: []tls.Certificate{{Certificate: [][]byte{der}, PrivateKey: priv}},
		MinVersion:   tls.VersionTLS12,
	}
}

func TestGatewayTLSHandshake(t *testing.T) {
	srv := NewServer(Options{
		ServerConfig: config.ServerConfig{
			Host:           "127.0.0.1",
			Port:           0,
			MaxConnections: 10,
			QueryTimeout:   5 * time.Second,
		},
		Authenticator: TrustAuthenticator{},
		Handler:       &DefaultHandler{},
		TLSConfig:     selfSignedTLSConfig(t),
		Logger:        telemetry.NewLogger("error", io.Discard),
	})
	addr, err := srv.Listen()
	if err != nil {
		t.Fatalf("Listen() error: %v", err)
	}
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	go func() { _ = srv.Serve(ctx) }()
	defer srv.Shutdown(context.Background())

	host, port, _ := net.SplitHostPort(addr.String())
	cfg, err := pgx.ParseConfig(fmt.Sprintf("postgres://crossdb@%s:%s/crossdb?sslmode=require", host, port))
	if err != nil {
		t.Fatalf("ParseConfig: %v", err)
	}
	cfg.TLSConfig = &tls.Config{InsecureSkipVerify: true}

	conn, err := pgx.ConnectConfig(ctx, cfg)
	if err != nil {
		t.Fatalf("TLS pgx connect failed: %v", err)
	}
	defer conn.Close(ctx)

	var one int32
	if err := conn.QueryRow(ctx, "SELECT 1").Scan(&one); err != nil || one != 1 {
		t.Fatalf("SELECT 1 over TLS failed: one=%d err=%v", one, err)
	}
}

type blockingHandler struct {
	started chan *Session
}

func (b *blockingHandler) HandleQuery(ctx context.Context, sess *Session, _ string) (*result.ResultSet, error) {
	b.started <- sess
	<-ctx.Done()
	return nil, ctx.Err()
}

func TestGatewayCancelRequest(t *testing.T) {
	bh := &blockingHandler{started: make(chan *Session, 1)}
	srv := NewServer(Options{
		ServerConfig: config.ServerConfig{
			Host:           "127.0.0.1",
			Port:           0,
			MaxConnections: 10,
			QueryTimeout:   10 * time.Second,
		},
		Authenticator: TrustAuthenticator{},
		Handler:       bh,
		Logger:        telemetry.NewLogger("error", io.Discard),
	})
	addr, err := srv.Listen()
	if err != nil {
		t.Fatalf("Listen() error: %v", err)
	}
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	go func() { _ = srv.Serve(ctx) }()
	defer srv.Shutdown(context.Background())

	conn, err := connectPgxSimple(ctx, addr.String(), "crossdb", "")
	if err != nil {
		t.Fatalf("connect failed: %v", err)
	}
	defer conn.Close(ctx)

	errCh := make(chan error, 1)
	go func() {
		_, err := conn.Exec(ctx, "SELECT 1")
		errCh <- err
	}()

	sess := <-bh.started

	// Send PostgreSQL CancelRequest on a separate TCP connection
	cancelConn, err := net.Dial("tcp", addr.String())
	if err != nil {
		t.Fatalf("dial cancel conn: %v", err)
	}
	buf, _ := (&pgproto3.CancelRequest{ProcessID: sess.BackendPID, SecretKey: sess.SecretKey}).Encode(nil)
	_, _ = cancelConn.Write(buf)
	_ = cancelConn.Close()

	select {
	case qErr := <-errCh:
		if qErr == nil || !strings.Contains(qErr.Error(), "57014") {
			t.Fatalf("expected SQLSTATE 57014 cancellation error, got: %v", qErr)
		}
	case <-time.After(3 * time.Second):
		t.Fatal("timed out waiting for query cancellation")
	}
}

func TestGatewayConcurrentClients(t *testing.T) {
	addr, cleanup := startTestServer(t, TrustAuthenticator{}, 32)
	defer cleanup()

	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()

	var wg sync.WaitGroup
	errCh := make(chan error, 16)
	for i := 0; i < 16; i++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			conn, err := connectPgxSimple(ctx, addr, "crossdb", "")
			if err != nil {
				errCh <- err
				return
			}
			defer conn.Close(ctx)
			var one int32
			if err := conn.QueryRow(ctx, "SELECT 1").Scan(&one); err != nil {
				errCh <- err
				return
			}
			if one != 1 {
				errCh <- fmt.Errorf("got %d, want 1", one)
			}
		}()
	}
	wg.Wait()
	close(errCh)
	for err := range errCh {
		t.Errorf("concurrent client error: %v", err)
	}
}

func TestGatewayPgAdminStartupQueries(t *testing.T) {
	addr, cleanup := startTestServer(t, TrustAuthenticator{}, 10)
	defer cleanup()

	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()

	conn, err := connectPgxSimple(ctx, addr, "crossdb", "")
	if err != nil {
		t.Fatalf("connect failed: %v", err)
	}
	defer conn.Close(ctx)

	// 1. pgAdmin 4 user_info query (fixes: ServerManager object has no attribute user_info)
	var (
		id            int32
		name          string
		isSuper       bool
		canCreateRole bool
		canCreateDB   bool
		canLogin      bool
	)
	err = conn.QueryRow(ctx, `
		SELECT
			oid as id, rolname as name, rolsuper as is_superuser,
			rolcreaterole as can_create_role, rolcreatedb as can_create_db,
			rolcanlogin as can_login
		FROM pg_catalog.pg_roles
		WHERE rolname = current_user
	`).Scan(&id, &name, &isSuper, &canCreateRole, &canCreateDB, &canLogin)
	if err != nil {
		t.Fatalf("pgAdmin pg_roles query failed: %v", err)
	}
	if name != "crossdb" || !canLogin {
		t.Fatalf("unexpected user_info: name=%q canLogin=%v", name, canLogin)
	}

	// 2. server_version_num & current_setting
	var verNum string
	if err := conn.QueryRow(ctx, "SELECT current_setting('server_version_num')").Scan(&verNum); err != nil || verNum != "160000" {
		t.Fatalf("current_setting('server_version_num') = %q, err=%v", verNum, err)
	}

	// 3. pgAdmin 4 replication_type.sql probe (fixes: list index out of range on res['rows'][0]['type'])
	var replType *string
	if err := conn.QueryRow(ctx, `
		SELECT CASE
			WHEN (SELECT count(extname) FROM pg_catalog.pg_extension WHERE extname='bdr') > 0 THEN 'pgd'
			WHEN (SELECT COUNT(*) FROM pg_catalog.pg_replication_slots) > 0 THEN 'log'
			ELSE NULL
		END as type
	`).Scan(&replType); err != nil {
		t.Fatalf("pgAdmin replication_type query failed: %v", err)
	}

	// 4. Transaction control no-ops
	for _, stmt := range []string{"BEGIN", "COMMIT", "ROLLBACK", "SET DateStyle=ISO"} {
		if _, err := conn.Exec(ctx, stmt); err != nil {
			t.Fatalf("%s failed: %v", stmt, err)
		}
	}
}
