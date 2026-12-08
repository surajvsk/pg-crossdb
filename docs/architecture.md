# PG CrossDB Architecture

PG CrossDB is a modular, read-only distributed SQL query gateway written in Go.

## Pipeline Overview

1. **Gateway (`internal/gateway`)**: Accepts PostgreSQL v3 client connections over TCP (with optional TLS upgrade), authenticates clients, enforces `max_connections`, tracks active sessions for `CancelRequest`, and dispatches Simple and Extended Query protocol messages.
2. **Parser (`internal/parser`)**: Parses SQL via `github.com/wasilibs/go-pgquery` (zero-CGO `libpg_query` over WebAssembly) into an engine-native AST, strictly rejecting mutating statements (DML/DDL) and multi-statement batches.
3. **Catalog (`internal/catalog`)**: Resolves 2-part (`db_alias.table`) and 3-part (`db_alias.schema.table`) table references against remote `pg_catalog` metadata cached with a TTL.
4. **Validator (`internal/validator`)**: Verifies database aliases, table/column existence, ambiguity, `*` wildcard expansion, aggregate rules, and type-family compatibility.
5. **Logical Planner (`internal/planner`)**: Converts validated queries into a relational algebra tree (`Scan`, `Join`, `Filter`, `Aggregate`, `Distinct`, `Sort`, `Project`, `Limit`).
6. **Optimizer (`internal/optimizer`)**: Applies predicate pushdown, projection pushdown, safe `LIMIT` pushdown, and cost-based `INNER JOIN` build-side selection.
7. **Physical Planner & Executor (`internal/planner`, `internal/executor`)**: Lowers logical plans to pull-based Volcano operators (`RemoteScan`, `HashJoin`, `NestedLoopJoin`, `Filter`, `HashAggregate`, `Distinct`, `Sort`, `Projection`, `Limit`) with per-query memory tracking and context timeouts.
8. **Connector (`internal/connector`)**: Maintains independent `pgxpool.Pool` instances per registered database alias behind an engine-agnostic `Connector` interface.
9. **Result Encoder & Telemetry (`internal/result`, `internal/telemetry`)**: Encodes rows into PostgreSQL wire messages, redacts secrets in structured `slog` logs, and serves `/metrics` (Prometheus) and `/healthz`.
