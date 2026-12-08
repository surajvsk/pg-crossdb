package telemetry

import (
	"bytes"
	"strings"
	"testing"
)

func TestLoggerRedactsSensitiveFields(t *testing.T) {
	var buf bytes.Buffer
	logger := NewLogger("debug", &buf)

	logger.Info("connecting",
		"alias", "database1",
		"host", "localhost",
		"password", "top-secret-password",
		"db_dsn", "postgres://user:pass@localhost:5433/db",
		"auth_token", "tok_12345",
	)

	out := buf.String()
	for _, leaked := range []string{"top-secret-password", "postgres://user:pass", "tok_12345"} {
		if strings.Contains(out, leaked) {
			t.Errorf("log output leaked sensitive value %q: %s", leaked, out)
		}
	}
	if !strings.Contains(out, "[REDACTED]") {
		t.Errorf("expected [REDACTED] marker in log output: %s", out)
	}
	if !strings.Contains(out, "alias=database1") {
		t.Errorf("expected non-sensitive alias field in log output: %s", out)
	}
}
