package gateway

import (
	"crypto/subtle"
	"fmt"
	"io"

	"github.com/jackc/pgx/v5/pgproto3"
	"github.com/surajvsk/pg-crossdb/internal/result"
)

// Authenticator authenticates incoming PostgreSQL client sessions during startup.
type Authenticator interface {
	Authenticate(backend *pgproto3.Backend, w io.Writer, user, database string) error
}

// TrustAuthenticator accepts all connections without requesting credentials (development default).
type TrustAuthenticator struct{}

func (TrustAuthenticator) Authenticate(_ *pgproto3.Backend, w io.Writer, _, _ string) error {
	return writeBackendMessage(w, &pgproto3.AuthenticationOk{})
}

// PasswordAuthenticator enforces cleartext password authentication for a configured user/password.
type PasswordAuthenticator struct {
	Username string
	Password string
}

func (a PasswordAuthenticator) Authenticate(backend *pgproto3.Backend, w io.Writer, user, _ string) error {
	if err := writeBackendMessage(w, &pgproto3.AuthenticationCleartextPassword{}); err != nil {
		return err
	}

	msg, err := backend.Receive()
	if err != nil {
		return fmt.Errorf("receive password message: %w", err)
	}

	pwMsg, ok := msg.(*pgproto3.PasswordMessage)
	if !ok {
		pgErr := result.AuthError("expected password message during authentication")
		_ = result.EncodeError(w, pgErr)
		return pgErr
	}

	userMatch := a.Username == "" || subtle.ConstantTimeCompare([]byte(user), []byte(a.Username)) == 1
	passMatch := subtle.ConstantTimeCompare([]byte(pwMsg.Password), []byte(a.Password)) == 1
	if !userMatch || !passMatch {
		pgErr := result.AuthError(fmt.Sprintf("password authentication failed for user %q", user))
		_ = result.EncodeError(w, pgErr)
		return pgErr
	}

	return writeBackendMessage(w, &pgproto3.AuthenticationOk{})
}

func writeBackendMessage(w io.Writer, msg pgproto3.BackendMessage) error {
	buf, err := msg.Encode(nil)
	if err != nil {
		return err
	}
	_, err = w.Write(buf)
	return err
}
