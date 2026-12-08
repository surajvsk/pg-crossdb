package telemetry

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"sync/atomic"
	"time"

	"github.com/surajvsk/pg-crossdb/internal/connector"
)

// Metrics tracks runtime gateway and query metrics in Prometheus exposition format.
type Metrics struct {
	activeConns       atomic.Int64
	totalConns        atomic.Int64
	queriesOK         atomic.Int64
	queriesErr        atomic.Int64
	queryDurationUsec atomic.Int64
	connMgr           *connector.Manager
}

// NewMetrics constructs a Metrics collector optionally wired to a connector.Manager
// for pool utilization and /healthz checks.
func NewMetrics(connMgr *connector.Manager) *Metrics {
	return &Metrics{connMgr: connMgr}
}

func (m *Metrics) IncActiveConns() {
	if m == nil {
		return
	}
	m.activeConns.Add(1)
	m.totalConns.Add(1)
}

func (m *Metrics) DecActiveConns() {
	if m == nil {
		return
	}
	m.activeConns.Add(-1)
}

func (m *Metrics) ObserveQuery(duration time.Duration, err error) {
	if m == nil {
		return
	}
	if err != nil {
		m.queriesErr.Add(1)
	} else {
		m.queriesOK.Add(1)
	}
	m.queryDurationUsec.Add(duration.Microseconds())
}

// Handler returns an http.Handler serving /metrics (Prometheus text format) and /healthz.
func (m *Metrics) Handler() http.Handler {
	mux := http.NewServeMux()
	mux.HandleFunc("/metrics", m.serveMetrics)
	mux.HandleFunc("/healthz", m.serveHealthz)
	return mux
}

func (m *Metrics) serveMetrics(w http.ResponseWriter, _ *http.Request) {
	w.Header().Set("Content-Type", "text/plain; version=0.0.4; charset=utf-8")

	okCount := m.queriesOK.Load()
	errCount := m.queriesErr.Load()
	durSec := float64(m.queryDurationUsec.Load()) / 1e6

	fmt.Fprintf(w, "# HELP pg_crossdb_active_connections Current number of active client connections.\n")
	fmt.Fprintf(w, "# TYPE pg_crossdb_active_connections gauge\n")
	fmt.Fprintf(w, "pg_crossdb_active_connections %d\n", m.activeConns.Load())

	fmt.Fprintf(w, "# HELP pg_crossdb_connections_total Total client connections accepted.\n")
	fmt.Fprintf(w, "# TYPE pg_crossdb_connections_total counter\n")
	fmt.Fprintf(w, "pg_crossdb_connections_total %d\n", m.totalConns.Load())

	fmt.Fprintf(w, "# HELP pg_crossdb_queries_total Total SQL queries processed.\n")
	fmt.Fprintf(w, "# TYPE pg_crossdb_queries_total counter\n")
	fmt.Fprintf(w, "pg_crossdb_queries_total{status=\"ok\"} %d\n", okCount)
	fmt.Fprintf(w, "pg_crossdb_queries_total{status=\"error\"} %d\n", errCount)

	fmt.Fprintf(w, "# HELP pg_crossdb_query_duration_seconds_sum Total query execution time in seconds.\n")
	fmt.Fprintf(w, "# TYPE pg_crossdb_query_duration_seconds_sum counter\n")
	fmt.Fprintf(w, "pg_crossdb_query_duration_seconds_sum %.6f\n", durSec)

	fmt.Fprintf(w, "# HELP pg_crossdb_query_duration_seconds_count Total timed queries.\n")
	fmt.Fprintf(w, "# TYPE pg_crossdb_query_duration_seconds_count counter\n")
	fmt.Fprintf(w, "pg_crossdb_query_duration_seconds_count %d\n", okCount+errCount)

	if m.connMgr != nil {
		fmt.Fprintf(w, "# HELP pg_crossdb_pool_acquired_conns Currently acquired remote pool connections.\n")
		fmt.Fprintf(w, "# TYPE pg_crossdb_pool_acquired_conns gauge\n")
		fmt.Fprintf(w, "# HELP pg_crossdb_pool_idle_conns Currently idle remote pool connections.\n")
		fmt.Fprintf(w, "# TYPE pg_crossdb_pool_idle_conns gauge\n")
		fmt.Fprintf(w, "# HELP pg_crossdb_pool_total_conns Total remote pool connections.\n")
		fmt.Fprintf(w, "# TYPE pg_crossdb_pool_total_conns gauge\n")

		for _, alias := range m.connMgr.Aliases() {
			if conn, ok := m.connMgr.Get(alias); ok {
				st := conn.Stats()
				fmt.Fprintf(w, "pg_crossdb_pool_acquired_conns{database=%q} %d\n", alias, st.AcquiredConns)
				fmt.Fprintf(w, "pg_crossdb_pool_idle_conns{database=%q} %d\n", alias, st.IdleConns)
				fmt.Fprintf(w, "pg_crossdb_pool_total_conns{database=%q} %d\n", alias, st.TotalConns)
			}
		}
	}
}

func (m *Metrics) serveHealthz(w http.ResponseWriter, r *http.Request) {
	ctx, cancel := context.WithTimeout(r.Context(), 5*time.Second)
	defer cancel()

	w.Header().Set("Content-Type", "application/json")
	if m.connMgr == nil {
		w.WriteHeader(http.StatusOK)
		_ = json.NewEncoder(w).Encode(map[string]any{"status": "ok"})
		return
	}

	statuses := m.connMgr.HealthCheck(ctx)
	allHealthy := true
	dbs := make(map[string]string, len(statuses))
	for _, st := range statuses {
		if st.Healthy {
			dbs[st.Alias] = "ok"
		} else {
			allHealthy = false
			dbs[st.Alias] = "unhealthy"
		}
	}

	if allHealthy {
		w.WriteHeader(http.StatusOK)
		_ = json.NewEncoder(w).Encode(map[string]any{"status": "ok", "databases": dbs})
		return
	}
	w.WriteHeader(http.StatusServiceUnavailable)
	_ = json.NewEncoder(w).Encode(map[string]any{"status": "degraded", "databases": dbs})
}
