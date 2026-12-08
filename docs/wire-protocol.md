# PostgreSQL Wire Protocol Support

PG CrossDB implements the PostgreSQL Frontend/Backend Protocol v3.0 using `github.com/jackc/pgx/v5/pgproto3`.

## Handshake & Security
- `SSLRequest`: Responds `'S'` and upgrades to TLS 1.2+ when `server.tls_cert_file` & `server.tls_key_file` are configured; otherwise responds `'N'`.
- `GSSEncRequest`: Declines with `'N'`.
- `CancelRequest`: Verifies `(BackendPID, SecretKey)` and cancels the target session's active query context (`SQLSTATE 57014`).
- Authentication: Supports `TrustAuthenticator` (default dev mode) and `PasswordAuthenticator` (constant-time check enabled via `CROSSDB_GATEWAY_PASSWORD`).

## Query Protocols
- **Simple Query (`Q`)**: Supported for `psql` and simple-mode clients; returns `RowDescription`, `DataRow`, `CommandComplete`, `EmptyQueryResponse`, `ErrorResponse`, and `ReadyForQuery`.
- **Extended Query (`P`, `B`, `D`, `E`, `C`, `H`, `S`)**: Supports `Parse`, `Bind` (text parameters), `Describe` (`'S'` and `'P'`), `Execute`, `Close`, `Flush`, and `Sync` for standard `pgx/v5`, `pg` (Node.js), `psycopg`, DBeaver, and pgAdmin drivers.

## Observability Endpoints
When `server.metrics_addr` is set (e.g., `":9090"`):
- `GET /metrics`: Prometheus text exposition (`pg_crossdb_active_connections`, `pg_crossdb_queries_total`, `pg_crossdb_query_duration_seconds_*`, and per-database pool gauges).
- `GET /healthz`: JSON health check pinging all configured remote databases (`200 OK` or `503 Service Unavailable`).
