# PG CrossDB — Developer Setup & Usage Guide

This guide explains how to set up, run, test, and connect to **PG CrossDB** both **with Docker** and **without Docker**.

---

## 1. Prerequisites

| Mode | Required Tools |
|---|---|
| **With Docker** *(fastest)* | Docker Desktop (or Docker Engine + Compose plugin) |
| **Without Docker (Native)** | Go **1.26+**, PostgreSQL **15+**, `psql` client |
| **Hybrid** | Go **1.26+** + Docker (for local test PostgreSQL only) |

---

## 2. Environment Variables (`.env`)

PG CrossDB **never allows plaintext passwords in YAML**. Passwords are always loaded from environment variables (or a local `.env` file, which is gitignored).

1. Copy the template if `.env` does not exist yet:
   ```powershell
   Copy-Item .env.example .env
   ```
2. Edit `.env` with your database passwords:
   ```env
   CROSSDB_DB1_PASSWORD=crossdb_dev_pass
   CROSSDB_DB2_PASSWORD=crossdb_dev_pass

   # Optional: require a password from SQL clients connecting to PG CrossDB
   # CROSSDB_GATEWAY_USER=crossdb
   # CROSSDB_GATEWAY_PASSWORD=change_me
   ```

---

## 3. Running PG CrossDB

### Option A: With Docker (No Local Go or PostgreSQL Needed)

Starts PostgreSQL 16 (pre-seeded with `database1.users` and `database2.orders` via `scripts/init-test-dbs.sql`) and the PG CrossDB gateway on port **`55432`**:

```powershell
# Windows PowerShell
.\scripts\dev.ps1 docker-up

# Or directly with Docker Compose (background mode)
docker compose up -d --build
```

Stop and clean up containers & volumes:
```powershell
.\scripts\dev.ps1 docker-down
```

---

### Option B: Without Docker (Native Go + Local PostgreSQL)

1. Create the test databases (`database1` and `database2`) and tables in your local PostgreSQL instance (see `scripts/init-test-dbs.sql`).
2. Verify connection settings in `config/databases.yaml` (host, port, username, `password_env`, schema).
3. Update `.env` with your local PostgreSQL password.
4. Validate config & connectivity, then start the server:
   ```powershell
   .\scripts\dev.ps1 check
   .\scripts\dev.ps1 run
   ```
   Or using `go` directly:
   ```bash
   go run ./cmd/crossdb -config config/databases.yaml -check
   go run ./cmd/crossdb -config config/databases.yaml
   ```

---

### Option C: Hybrid Mode (Docker PostgreSQL + Native Go)

Start only the pre-seeded PostgreSQL container on `localhost:5433`, then run PG CrossDB natively with Go:

```powershell
.\scripts\dev.ps1 docker-db
.\scripts\dev.ps1 run
```

---

## 4. Connecting SQL Clients

PG CrossDB listens on **`127.0.0.1:55432`** (native) or **`0.0.0.0:55432`** (Docker) and speaks PostgreSQL Wire Protocol v3 (both **Simple Query** and **Extended Query** protocols).

### `psql` (via Docker — no local `psql` required)
```powershell
docker exec -it pg-crossdb-postgres psql -h crossdb -p 55432 -U crossdb -d crossdb
```

### `psql` (local install)
```powershell
# Windows (adjust PostgreSQL version if needed)
& "C:\Program Files\PostgreSQL\15\bin\psql.exe" -h localhost -p 55432 -U crossdb -d crossdb

# Linux / macOS
psql -h localhost -p 55432 -U crossdb -d crossdb
```

### pgAdmin 4 (Step-by-Step)
1. Open **pgAdmin 4** → right-click **Servers** → **Register** → **Server...**
2. **General tab:** set **Name** to `PG CrossDB`.
3. **Connection tab:**
   | Field | Value |
   |---|---|
   | Host name/address | `localhost` |
   | Port | `55432` |
   | Maintenance database | `crossdb` |
   | Username | `crossdb` |
   | Password | *(empty in default dev mode, or `CROSSDB_GATEWAY_PASSWORD`)* |
4. Click **Save**, open **Tools → Query Tool**, and execute cross-database queries (`SHOW DATABASES;`, `SELECT ... FROM database1.users ...`).
   *(Note: Use the Query Tool directly; the sidebar schema tree is not emulated.)*

### DBeaver / DataGrip
Create a standard **PostgreSQL** connection using `localhost:55432`, database `crossdb`, user `crossdb`, and run queries in the SQL Editor.

### Application Drivers

- **Node.js (`pg` / `node-postgres`)**:
  ```bash
  npm install pg
  ```
  ```js
  import pg from "pg";
  const { Pool } = pg;

  const crossdb = new Pool({
    host: "127.0.0.1", // use "crossdb" inside the same Docker Compose network
    port: 55432,
    user: "crossdb",
    database: "crossdb",
  });

  const { rows } = await crossdb.query(
    `SELECT u.id, u.name, o.order_id, o.total_amount
     FROM database1.users u
     INNER JOIN database2.orders o ON u.id = o.user_id
     WHERE u.status = $1
     ORDER BY o.total_amount DESC`,
    ["active"]
  );
  console.log(rows);
  await crossdb.end();
  ```
- **Go (`pgx/v5`)**:
  ```go
  conn, err := pgx.Connect(ctx, "postgres://crossdb@localhost:55432/crossdb?sslmode=prefer")
  ```
- **Python (`psycopg`)**:
  ```python
  conn = psycopg.connect("host=localhost port=55432 user=crossdb dbname=crossdb")
  ```

---

## 5. Querying Across Databases

Use **`database_alias.table_name`** (uses the configured default schema, e.g. `public`) or **`database_alias.schema.table_name`** for explicit schemas.

```sql
-- List registered database aliases
SHOW DATABASES;

-- Cross-database INNER JOIN + WHERE + ORDER BY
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

-- Cross-database LEFT JOIN
SELECT u.name, o.order_id
FROM database1.users u
LEFT JOIN database2.orders o
    ON u.id = o.user_id
ORDER BY u.id, o.order_id;

-- Cross-database GROUP BY, HAVING, COUNT, SUM, AVG, MIN, MAX
SELECT
    u.id,
    u.name,
    COUNT(o.order_id) AS total_orders,
    SUM(o.total_amount) AS total_spent
FROM database1.users u
LEFT JOIN database2.orders o
    ON u.id = o.user_id
GROUP BY u.id, u.name
HAVING COUNT(o.order_id) >= 1
ORDER BY total_spent DESC;

-- DISTINCT & LIMIT
SELECT DISTINCT u.status FROM database1.users u LIMIT 10;

-- Inspect physical execution plan, pushed-down remote SQL, and cost estimate
EXPLAIN
SELECT u.name, o.total_amount
FROM database1.users u
INNER JOIN database2.orders o ON u.id = o.user_id
WHERE u.status = 'active';
```

> **Read-Only Enforcement:** `INSERT`, `UPDATE`, `DELETE`, `DDL`, `SELECT INTO`, `FOR UPDATE`, and multi-statement queries are rejected at the AST level.

---

## 6. Configuring Your Own Databases & Production Options

Edit `config/databases.yaml` (native) or `config/databases.docker.yaml` (Docker):

```yaml
server:
  host: "127.0.0.1"          # use "0.0.0.0" in Docker
  port: 55432
  max_connections: 100
  query_timeout: 60s
  read_only: true
  log_level: info             # debug | info | warn | error
  memory_limit_mb: 256        # per-query memory ceiling (default 256 MiB)
  metrics_addr: ":9090"       # optional: enables GET /metrics and GET /healthz
  # tls_cert_file: /path/to/server.crt
  # tls_key_file:  /path/to/server.key

databases:
  billing_db:
    driver: postgres
    host: localhost           # use "host.docker.internal" from Docker to reach host PostgreSQL
    port: 5432
    database: billing
    username: readonly_user
    password_env: BILLING_DB_PASSWORD
    schema: public
    max_connections: 10
    ssl_mode: prefer          # disable | allow | prefer | require | verify-ca | verify-full
```

Then add `BILLING_DB_PASSWORD=...` to `.env` (and pass it under `services.crossdb.environment` in `docker-compose.yml` if running in Docker).

### Metrics & Health Endpoints
When `server.metrics_addr` is configured (e.g. `":9090"`):
- `GET http://localhost:9090/metrics` — Prometheus metrics (`pg_crossdb_active_connections`, `pg_crossdb_queries_total`, `pg_crossdb_query_duration_seconds_*`, and per-database pool gauges).
- `GET http://localhost:9090/healthz` — JSON health check pinging all configured databases (`200 OK` or `503 Service Unavailable`).

---

## 7. Development & Testing Commands

`scripts/dev.ps1` automatically uses local Go when installed and falls back to the `golang:1.26-alpine` Docker image otherwise.

| Task | PowerShell (`scripts/dev.ps1`) | Make (`Makefile`) |
|---|---|---|
| Run unit & protocol tests | `.\scripts\dev.ps1 test` | `make test` / `make docker-test` |
| Run static analysis (`go vet`) | `.\scripts\dev.ps1 vet` | `make vet` / `make docker-vet` |
| Tidy `go.mod` / `go.sum` | `.\scripts\dev.ps1 tidy` | `make tidy` / `make docker-tidy` |
| Build binary | `.\scripts\dev.ps1 build` | `make build` |
| Run full Docker stack | `.\scripts\dev.ps1 docker-up` | `make docker-up` |
| Stop Docker stack | `.\scripts\dev.ps1 docker-down` | `make docker-down` |

---

## 8. Troubleshooting

- **`environment variable "CROSSDB_DB1_PASSWORD" is not set`**: Ensure `.env` exists in the project root or export the variable in your shell.
- **`plaintext 'password' field is not allowed in YAML`**: Replace `password:` with `password_env: MY_ENV_VAR` in YAML and put the value in `.env`.
- **Docker container cannot reach host PostgreSQL**: Use `host: host.docker.internal` instead of `localhost` in `config/databases.docker.yaml`.
- **Port `5433` or `55432` already in use**: Change the published port in `docker-compose.yml` or `server.port` in `config/databases.yaml`.
- **Further Reading**: See [architecture.md](architecture.md), [query-planner.md](query-planner.md), and [wire-protocol.md](wire-protocol.md).
