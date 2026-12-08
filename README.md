![PG CrossDB Banner](docs/banner.svg)

# PG CrossDB

**A PostgreSQL-Compatible Cross-Database Query Engine**

> **One connection. Multiple PostgreSQL databases. One SQL query.**

PG CrossDB is a standalone, read-only SQL query gateway written in Go that lets developers query and join tables across multiple PostgreSQL databases over a single PostgreSQL-compatible connection — without `dblink()` or `postgres_fdw`.

```sql
SELECT
    u.id,
    u.name,
    u.email,
    o.order_id,
    o.total_amount
FROM database1.users AS u
INNER JOIN database2.orders AS o
    ON u.id = o.user_id
WHERE u.status = 'active'
ORDER BY o.total_amount DESC;
```

Connect with **`psql`**, **pgAdmin**, **DBeaver**, **Go (`pgx`)**, **Node.js (`pg`)**, or **Python (`psycopg`)** just like a regular PostgreSQL server.

---

## Features

- **PostgreSQL Wire Protocol v3**: Supports both **Simple Query** (`psql`) and **Extended Query** (`Parse`/`Bind`/`Describe`/`Execute`/`Sync` for `pgx`, `pg`, `psycopg`, DBeaver, pgAdmin).
- **Cross-Database Joins**: `INNER JOIN` and `LEFT JOIN` via in-memory `HashJoin` (equi-joins) and `NestedLoopJoin` (general joins) with proper SQL `NULL` semantics.
- **Query Optimizer**:
  - **Predicate Pushdown**: Pushes single-table `WHERE` filters into parameterized remote SQL while preserving `LEFT JOIN` semantics.
  - **Projection Pushdown**: Fetches only columns actually required by the query.
  - **Dynamic Semi-Join (`IN`-list) Pushdown & Zero-Match Short-Circuit**: Pushes selective build-side join keys as parameterized `IN ($1, ...)` filters into the probe database (using remote B-tree indexes) and skips probe scans when the build side is empty.
  - **Safe `LIMIT` Pushdown** & **Cost-Based `INNER JOIN` Build-Side Ordering**.
  - **`EXPLAIN`**: Inspect physical operators, pushed-down remote SQL, and estimated transfer/execution costs.
- **SQL Analytics**: `WHERE`, `ORDER BY`, `LIMIT` / `OFFSET`, `GROUP BY`, `HAVING`, `COUNT`, `SUM`, `AVG`, `MIN`, `MAX`, `DISTINCT`, `IN`, `BETWEEN`, `LIKE`/`ILIKE`, `IS [NOT] NULL`.
- **Database Aliases**: Reference tables as `database_alias.table` (default schema) or `database_alias.schema.table`.
- **Read-Only by Design**: Rejects `INSERT`, `UPDATE`, `DELETE`, `DDL`, `SELECT INTO`, `FOR UPDATE`, and multi-statement batches at the AST level.
- **Production Controls**: Independent `pgxpool` connection pools, TLS 1.2+ upgrade (`SSLRequest`), active query cancellation (`CancelRequest`), per-query timeouts & memory ceilings, secret-redacted `slog` logging, and Prometheus `/metrics` + `/healthz` endpoints.
- **Zero-CGO Pure Go Build**: Uses `github.com/wasilibs/go-pgquery` (official `libpg_query` via WebAssembly) — compiles cleanly on Windows, Linux, macOS, and Alpine Docker with `CGO_ENABLED=0`.

---

## Quick Start

### Option 1: With Docker *(No Local Go or PostgreSQL Required)*

1. Copy `.env.example` to `.env`:
   ```powershell
   Copy-Item .env.example .env
   ```
2. Start PostgreSQL 16 (pre-seeded with `database1.users` and `database2.orders`) + PG CrossDB on port `55432`:
   ```powershell
   # Windows PowerShell
   .\scripts\dev.ps1 docker-up

   # Linux / macOS
   docker compose up --build
   ```
3. Connect with `psql` and run a cross-database join:
   ```bash
   docker exec -it pg-crossdb-postgres psql -h crossdb -p 55432 -U crossdb -d crossdb
   ```

```sql
SHOW DATABASES;

SELECT
    u.id,
    u.name,
    u.email,
    o.order_id,
    o.total_amount
FROM database1.users AS u
INNER JOIN database2.orders AS o
    ON u.id = o.user_id
WHERE u.status = 'active'
ORDER BY o.total_amount DESC;
```

Output:
```text
 id | name  |       email       | order_id | total_amount
----+-------+-------------------+----------+--------------
  1 | Rahul | rahul@example.com |      101 |      5000.00
  2 | Amit  | amit@example.com  |      102 |      2500.00
  1 | Rahul | rahul@example.com |      103 |      1500.00
(3 rows)
```

### Option 2: Without Docker *(Native Go 1.26+)*

1. Configure your databases in `config/databases.yaml` and set passwords in `.env`.
2. Validate config & connectivity, then run:
   ```bash
   go run ./cmd/crossdb -config config/databases.yaml -check
   go run ./cmd/crossdb -config config/databases.yaml
   ```
3. Connect from any PostgreSQL client:
   ```bash
   psql -h localhost -p 55432 -U crossdb -d crossdb
   ```

> For detailed setup instructions (Hybrid mode, connecting pgAdmin/DBeaver/Node/Python, custom databases, and troubleshooting), see **[docs/developer-guide.md](docs/developer-guide.md)**.

---

## Using with Node.js

PG CrossDB runs as a standalone gateway service (Docker or native binary) on port `55432`. Your Node.js app connects using the standard **`pg`** (`node-postgres`) driver — no custom SDK required.

```bash
npm install pg
```

```js
import pg from "pg";
const { Pool } = pg;

const crossdb = new Pool({
  host: "127.0.0.1", // use "crossdb" if your Node.js app runs in the same Docker network
  port: 55432,
  user: "crossdb",
  database: "crossdb",
  // password: process.env.CROSSDB_GATEWAY_PASSWORD, // if gateway auth is enabled
});

// Example 1: Cross-database INNER JOIN with parameter ($1)
async function getActiveUserOrders(status = "active") {
  const { rows } = await crossdb.query(
    `
    SELECT
      u.id,
      u.name,
      u.email,
      o.order_id,
      o.total_amount
    FROM database1.users AS u
    INNER JOIN database2.orders AS o
      ON u.id = o.user_id
    WHERE u.status = $1
    ORDER BY o.total_amount DESC
    `,
    [status]
  );
  return rows;
}

// Example 2: Cross-database GROUP BY Analytics
async function getUserSpendSummary() {
  const { rows } = await crossdb.query(`
    SELECT
      u.id,
      u.name,
      COUNT(o.order_id) AS total_orders,
      SUM(o.total_amount) AS total_spent
    FROM database1.users u
    LEFT JOIN database2.orders o ON u.id = o.user_id
    GROUP BY u.id, u.name
    ORDER BY u.id
  `);
  return rows;
}

console.log(await getActiveUserOrders("active"));
console.log(await getUserSpendSummary());
await crossdb.end();
```

A runnable sample project is available in [`examples/nodejs/`](examples/nodejs/index.js).

**Tips for Node.js Developers:**
- **Read vs. Write Split:** PG CrossDB is read-only (`SELECT`, `JOIN`, `GROUP BY`, dashboards, reporting APIs). Keep `INSERT`, `UPDATE`, and `DELETE` on each service's native PostgreSQL connection.
- **ORMs (Prisma / Knex / Drizzle / TypeORM):** Works via raw SQL queries (`knex.raw(...)`, `prisma.$queryRaw`, etc.) since PG CrossDB speaks standard PostgreSQL Wire Protocol v3.
- **Docker Network:** If your Node.js app also runs inside Docker Compose, use `host: "crossdb"` instead of `"127.0.0.1"`.

---

## Using with pgAdmin

1. Open **pgAdmin 4**.
2. Right-click **Servers** → **Register** → **Server...**
3. **General tab:**
   - **Name:** `PG CrossDB`
4. **Connection tab:**
   - **Host name/address:** `localhost`
   - **Port:** `55432`
   - **Maintenance database:** `crossdb`
   - **Username:** `crossdb`
   - **Password:** *(leave empty in default dev mode, or enter `CROSSDB_GATEWAY_PASSWORD` if configured)*
5. Click **Save**, then open **Tools → Query Tool** and run:
   ```sql
   SHOW DATABASES;

   SELECT u.name, o.order_id, o.total_amount
   FROM database1.users u
   INNER JOIN database2.orders o ON u.id = o.user_id
   WHERE u.status = 'active';
   ```

> **Note:** Use pgAdmin's **Query Tool** directly (PG CrossDB is a query gateway and does not emulate PostgreSQL's full `pg_catalog` object browser tree).

---

## Architecture

```text
SQL Client (psql / pgAdmin / DBeaver / App)
                    |
                    v  PostgreSQL Wire Protocol (:55432)
        +-----------------------+
        |   internal/gateway    |  TCP / TLS / Auth / Simple & Extended Query
        +-----------------------+
                    |
                    v
        +-----------------------+
        |    internal/parser    |  PostgreSQL AST (wasilibs/go-pgquery)
        +-----------------------+
                    |
                    v
        +-----------------------+
        |  catalog & validator  |  Alias resolution, pg_catalog cache, type checks
        +-----------------------+
                    |
                    v
        +-----------------------+
        |  planner & optimizer  |  Pushdowns (WHERE/Projection/LIMIT), cost model
        +-----------------------+
                    |
                    v
        +-----------------------+
        |   internal/executor   |  Volcano operators (HashJoin, Aggregate, Sort...)
        +-----------------------+
               /         \
              v           v
      +------------+ +------------+
      |  pgxpool 1 | |  pgxpool 2 |   internal/connector
      +------------+ +------------+
            |               |
            v               v
       PostgreSQL      PostgreSQL
       database1       database2
```

---

## Configuration

PG CrossDB uses YAML configuration (`config/databases.yaml` for native, `config/databases.docker.yaml` for Docker). Plaintext `password` keys in YAML are explicitly rejected; passwords must come from environment variables (`password_env`).

```yaml
server:
  host: "127.0.0.1"
  port: 55432
  max_connections: 100
  query_timeout: 60s
  read_only: true
  log_level: info
  memory_limit_mb: 256
  # metrics_addr: ":9090"
  # tls_cert_file: "/path/to/server.crt"
  # tls_key_file: "/path/to/server.key"

databases:
  database1:
    driver: postgres
    host: localhost
    port: 5433
    database: database1
    username: postgres
    password_env: CROSSDB_DB1_PASSWORD
    schema: public
    max_connections: 10

  database2:
    driver: postgres
    host: localhost
    port: 5433
    database: database2
    username: postgres
    password_env: CROSSDB_DB2_PASSWORD
    schema: public
    max_connections: 10
```

Optional gateway client authentication can be enabled via `CROSSDB_GATEWAY_USER` and `CROSSDB_GATEWAY_PASSWORD`.

---

## Project Structure

```text
pg-crossdb/
├── cmd/crossdb/           # CLI entrypoint & graceful shutdown
├── config/                # YAML loader, validation, .env loader
├── internal/
│   ├── gateway/           # PostgreSQL v3 server, TLS, auth, CancelRequest, Simple/Extended query
│   ├── parser/            # Zero-CGO PostgreSQL parser & read-only AST extractor
│   ├── catalog/           # Database alias resolution & TTL pg_catalog metadata cache
│   ├── validator/         # Table/column/ambiguity/type/aggregate validator
│   ├── planner/           # Logical & physical relational algebra plans + EXPLAIN
│   ├── optimizer/         # Predicate/projection/LIMIT pushdowns, cost model & join ordering
│   ├── connector/         # Engine-agnostic Connector interface & independent pgxpool pools
│   ├── executor/          # Volcano operators (RemoteScan, HashJoin, NLJ, Aggregate, Distinct, Sort, Limit)
│   ├── result/            # PostgreSQL wire encoding & numeric/NULL formatting
│   └── telemetry/         # Secret-redacting slog logger, Prometheus /metrics & /healthz
├── docs/                  # Developer guide, architecture, planner & wire-protocol docs
├── examples/              # Example SQL queries & YAML config
├── scripts/               # dev.ps1 runner & PostgreSQL seed script
├── Dockerfile             # Multi-stage static Alpine image
├── docker-compose.yml     # Local PostgreSQL 16 + PG CrossDB stack
└── Makefile               # Native & Docker dev targets
```

---

## Comparison with Other Tools

PG CrossDB is designed as a lightweight, zero-DDL, PostgreSQL-wire-compatible gateway for operational and microservice cross-database queries. Here is an architectural comparison with commonly used alternatives:

| Dimension | PG CrossDB | `postgres_fdw` | DuckDB (`postgres` ext) | Trino / Presto |
|---|---|---|---|---|
| **Deployment Model** | Single Go binary (~20–30 MB RAM, fast startup) | Extension inside PostgreSQL | Embedded in-process library / CLI | Distributed JVM cluster (coordinator + workers) |
| **Client Protocol** | Native PostgreSQL wire protocol (`psql`, `pgx`, `pg`, `psycopg`, DBeaver, pgAdmin) | Native PostgreSQL | Embedded API / CLI | Trino / Presto JDBC & CLI |
| **Setup Overhead** | 1 YAML file + `.env` (zero remote DDL) | `CREATE SERVER`, `USER MAPPING`, `IMPORT FOREIGN SCHEMA` | `ATTACH` per session | Cluster config + catalog connectors |
| **Filtered Microservice Joins (100 – 500k rows)** | Fast (`WHERE`, column, and dynamic `IN`-list semi-join pushdown + `HashJoin`) | Fast (no extra proxy hop) | Fast | Higher coordination latency |
| **Heavy Analytics (10M+ rows)** | Row-at-a-time Volcano engine, in-memory limit | Moderate | Best-in-class (C++ vectorized SIMD, multi-threaded) | Best-in-class at terabyte cluster scale |

> *Choose **PG CrossDB** when you want existing PostgreSQL tools and services to query multiple PostgreSQL databases with minimal setup. Choose **DuckDB** for heavy single-node analytics or **Trino/Presto** for multi-terabyte, multi-engine data lakes.*

### Local Benchmark (10,000 Users × 50,000 Orders)

Measured on local Docker Compose (`postgres:16-alpine` + `pg-crossdb`, warm cache, indexed `orders.user_id`):

| Query | Without Semi-Join Pushdown | With Semi-Join Pushdown | Speedup |
|---|---|---|---|
| Selective `INNER JOIN` (`WHERE u.tier = 'vip'`, 50 users × 50k orders, `ORDER BY DESC LIMIT 5`) | `51.5 ms` (50,000 rows fetched) | **`17.7 ms`** (250 rows fetched via `IN ($1..$50)`) | **2.9x faster** (99.5% less network transfer) |
| Zero-match `INNER JOIN` (`WHERE u.tier = 'nonexistent'` × 50k orders) | `20.8 ms` | **`1.3 ms`** (short-circuited; remote orders table skipped) | **15.8x faster** |
| Full 50k cross-DB `GROUP BY` + `COUNT` + `SUM` (10k × 50k rows) | `81.4 ms` | **`86.8 ms`** (< 0.09s for 50k joined rows) | — |

---

## Development & Testing

Run all unit and wire-protocol tests (uses local Go when installed, or automatically falls back to Docker):

```powershell
# Windows PowerShell
.\scripts\dev.ps1 test
.\scripts\dev.ps1 vet

# Linux / macOS (with Go)
go test -v ./...
go vet ./...

# Linux / macOS (via Docker)
make docker-test
make docker-vet
```

---

## Roadmap & Current Status

- [x] **Phase 1**: Project foundation, strict YAML config, `.env` loading, independent `pgxpool` pools, health checks, redacted `slog`
- [x] **Phase 2**: PostgreSQL v3 wire-protocol gateway, authentication, Simple Query protocol, result/error encoding
- [x] **Phase 3**: Zero-CGO PostgreSQL SQL parser, `pg_catalog` metadata cache, alias resolution & SQL validator
- [x] **Phase 4**: Logical/physical planner & Volcano execution engine (`RemoteScan`, `Filter`, `Projection`, `HashJoin`, `NestedLoopJoin`, `Sort`, `Limit`)
- [x] **Phase 5**: Query optimizer (predicate pushdown, projection pushdown, safe `LIMIT` pushdown, cost estimation, join ordering, `EXPLAIN`)
- [x] **Phase 6**: `GROUP BY`, `HAVING`, `COUNT`/`SUM`/`AVG`/`MIN`/`MAX`, `DISTINCT`, and PostgreSQL Extended Query protocol
- [x] **Phase 7**: TLS 1.2+ support, `CancelRequest` query cancellation, Prometheus `/metrics` & `/healthz`, concurrency tests, Docker support & docs
- [ ] **Future**: Subqueries & CTEs, same-DB join pushdown, disk-spilling hash joins, SCRAM-SHA-256 auth, MySQL/SQLite connectors

### Non-Goals (Read-Only Engine)
- Distributed `INSERT` / `UPDATE` / `DELETE` or two-phase commit (2PC)
- Globally consistent cross-database snapshots
- Cross-database DDL or foreign key enforcement

---

## Documentation

- [Developer Setup & Usage Guide](docs/developer-guide.md)
- [Architecture Overview](docs/architecture.md)
- [Query Planner & Optimizer](docs/query-planner.md)
- [PostgreSQL Wire Protocol](docs/wire-protocol.md)

---

## Contributing

Contributions are welcome! Please keep components modular, include unit tests for new behavior, never commit credentials, and verify `gofmt`, `go vet ./...`, and `go test ./...` before opening a pull request.

---

## License

Licensed under the [MIT License](LICENSE).
