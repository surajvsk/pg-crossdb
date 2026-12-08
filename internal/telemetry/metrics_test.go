package telemetry

import (
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"
)

func TestMetricsAndHealthzEndpoints(t *testing.T) {
	m := NewMetrics(nil)
	m.IncActiveConns()
	m.ObserveQuery(25*time.Millisecond, nil)
	m.ObserveQuery(10*time.Millisecond, http.ErrAbortHandler)

	h := m.Handler()

	// 1. /metrics
	req := httptest.NewRequest(http.MethodGet, "/metrics", nil)
	rec := httptest.NewRecorder()
	h.ServeHTTP(rec, req)

	if rec.Code != http.StatusOK {
		t.Fatalf("GET /metrics status = %d, want 200", rec.Code)
	}
	body := rec.Body.String()
	for _, want := range []string{
		"pg_crossdb_active_connections 1",
		"pg_crossdb_connections_total 1",
		`pg_crossdb_queries_total{status="ok"} 1`,
		`pg_crossdb_queries_total{status="error"} 1`,
		"pg_crossdb_query_duration_seconds_count 2",
	} {
		if !strings.Contains(body, want) {
			t.Errorf("/metrics missing %q:\n%s", want, body)
		}
	}

	// 2. /healthz
	reqH := httptest.NewRequest(http.MethodGet, "/healthz", nil)
	recH := httptest.NewRecorder()
	h.ServeHTTP(recH, reqH)

	if recH.Code != http.StatusOK {
		t.Fatalf("GET /healthz status = %d, want 200", recH.Code)
	}
	if !strings.Contains(recH.Body.String(), `"ok"`) {
		t.Errorf("unexpected /healthz body: %s", recH.Body.String())
	}
}
