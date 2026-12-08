# PG CrossDB

**A PostgreSQL-Compatible Cross-Database Query Engine**

PG CrossDB is an independent, PostgreSQL-compatible query gateway that enables developers to execute SQL queries across multiple PostgreSQL databases using a single connection.

It allows users to write cross-database queries without manually creating `dblink()` connections or configuring `postgres_fdw`.

```sql
SELECT
    u.id,
    u.name,
    o.order_id,
    o.total_amount
FROM database1.users AS u
INNER JOIN database2.orders AS o
    ON u.id = o.user_id;
```

The goal is to make multiple PostgreSQL databases feel like one queryable data environment while preserving the ability to execute queries close to their source databases.

---

## Table of Contents

1. Project Overview
2. Problem Statement
3. Goals and Non-Goals
4. Key Features
5. Architecture
6. Technology Stack
7. Project Structure
8. Database Configuration
9. SQL Syntax and Query Semantics
10. Query Execution Lifecycle
11. Query Optimizer
12. Distributed Execution Engine
13. PostgreSQL Wire Protocol
14. Development Setup
15. Implementation Roadmap
16. Testing Strategy
17. Security
18. Performance and Scalability
19. Limitations and Design Considerations
20. Future Roadmap
21. Contribution Guidelines
22. License

---

# 1. Project Overview

PG CrossDB is a standalone SQL query engine that connects to multiple PostgreSQL databases and executes queries across them.

Instead of connecting independently to every database, applications connect to PG CrossDB through a single PostgreSQL-compatible endpoint.

### Traditional approach

Applications or database administrators generally need to configure mechanisms such as:

- `dblink()`
- `postgres_fdw`
- Application-level data fetching and joining
- Custom database synchronization

These approaches can introduce additional configuration, operational complexity, and application-level dependencies.

### PG CrossDB approach

PG CrossDB provides a central query gateway.

```text
                  SQL Client
             (psql / pgAdmin / App)
                       |
                       |
                       v
              PG CrossDB Gateway
                 Port: 55432
                       |
                       v
               SQL Query Engine
                       |
              Query Planner
                       |
              Query Optimizer
                       |
              Distributed Executor
                  /         \
                 /           \
                v             v
          PostgreSQL      PostgreSQL
          database1       database2
                |             |
                v             v
             users           orders
```

The application submits one SQL statement. PG CrossDB identifies the source databases, plans the query, executes the necessary operations, combines the results, and returns them through the PostgreSQL wire protocol.

---

# 2. Problem Statement

Consider two independent PostgreSQL databases:

**Database 1: `database1`**

Table: `users`

| id | name | email |
|---|---|---|
| 1 | Rahul | rahul@example.com |
| 2 | Amit | amit@example.com |

**Database 2: `database2`**

Table: `orders`

| order_id | user_id | total_amount |
|---|---|---|
| 101 | 1 | 5000 |
| 102 | 2 | 2500 |

A normal PostgreSQL connection cannot directly join tables from separate databases using ordinary SQL.

The desired experience is:

```sql
SELECT
    u.id,
    u.name,
    o.order_id,
    o.total_amount
FROM database1.users u
JOIN database2.orders o
    ON u.id = o.user_id;
```

PG CrossDB interprets the database-qualified table names and executes the query across the configured database connections.

**Important:** In PG CrossDB, `database1.users` means the configured database alias `database1` and the table `users`. This is a PG CrossDB convention, not a claim that PostgreSQL natively supports cross-database joins.

---

# 3. Goals and Non-Goals

## 3.1 Primary Goals

- Execute SQL queries across multiple PostgreSQL databases.
- Provide a PostgreSQL-compatible client connection.
- Avoid requiring users to write `dblink()` calls.
- Avoid requiring users to manually configure `postgres_fdw`.
- Support cross-database INNER JOIN and LEFT JOIN.
- Provide connection pooling for remote databases.
- Push filters and projections to source databases whenever safe.
- Minimize unnecessary data transfer.
- Provide query planning and execution visibility.
- Support multiple configured database connections.
- Keep the engine modular and extensible.

## 3.2 Initial Non-Goals

The first release will not attempt to implement everything PostgreSQL supports.

The following are outside the initial MVP:

- Distributed INSERT, UPDATE, and DELETE.
- Distributed transactions and two-phase commit.
- Global, strongly consistent snapshots across independent databases.
- Full PostgreSQL stored procedure compatibility.
- DDL execution across multiple databases.
- Every PostgreSQL extension and custom data type.
- Automatic replication or synchronization.
- Cross-database foreign key enforcement.

The first release will focus on reliable, read-only distributed SQL execution.

---

# 4. Key Features

## 4.1 Database Alias Management

Configure multiple databases using friendly aliases.

Example:

```sql
SELECT * FROM database1.users;
SELECT * FROM database2.orders;
SELECT * FROM database3.products;
```

## 4.2 Cross-Database JOIN

Supported initial join types:

- INNER JOIN
- LEFT JOIN

Planned join types:

- RIGHT JOIN
- FULL OUTER JOIN
- CROSS JOIN

## 4.3 SQL Filtering

Example:

```sql
SELECT *
FROM database1.users
WHERE status = 'active';
```

## 4.4 Projection Pushdown

Fetch only the columns required by the query.

Instead of fetching:

```sql
SELECT *
FROM database1.users;
```

when only two columns are needed, the engine should request:

```sql
SELECT id, name
FROM public.users;
```

## 4.5 WHERE Pushdown

Execute safe filters directly inside the source database.

Example:

```sql
SELECT
    u.name,
    o.total_amount
FROM database1.users u
JOIN database2.orders o
    ON u.id = o.user_id
WHERE u.status = 'active';
```

The engine should push the `u.status` filter to `database1` rather than transferring every user row.

## 4.6 Connection Pooling

Maintain reusable connections to remote PostgreSQL databases using `pgxpool`.

## 4.7 Query Timeout

Support configurable query execution timeouts.

## 4.8 Query Explain

Provide an execution plan showing:

- Source database scans
- Remote filters
- Join strategy
- Estimated rows
- Actual rows
- Data transfer estimates
- Execution time

## 4.9 PostgreSQL Client Compatibility

The gateway should support PostgreSQL clients such as:

- psql
- pgAdmin
- DBeaver
- Node.js PostgreSQL clients
- Go PostgreSQL clients

Compatibility will be implemented incrementally, beginning with the simple-query protocol.

---

# 5. Architecture

PG CrossDB will follow a modular architecture.

```text
                         SQL CLIENT
                             |
                             v
                  +----------------------+
                  | PostgreSQL Gateway   |
                  | Wire Protocol        |
                  +----------------------+
                             |
                             v
                  +----------------------+
                  | SQL Parser           |
                  | AST Generation      |
                  +----------------------+
                             |
                             v
                  +----------------------+
                  | Catalog Resolver     |
                  | Database Aliases     |
                  +----------------------+
                             |
                             v
                  +----------------------+
                  | SQL Validator        |
                  | Table / Column Check |
                  +----------------------+
                             |
                             v
                  +----------------------+
                  | Logical Planner      |
                  | Relational Algebra   |
                  +----------------------+
                             |
                             v
                  +----------------------+
                  | Query Optimizer       |
                  | Pushdown / Join Plan  |
                  +----------------------+
                             |
                             v
                  +----------------------+
                  | Physical Planner     |
                  | Scan / Hash Join     |
                  +----------------------+
                             |
                             v
                  +----------------------+
                  | Distributed Executor |
                  +----------------------+
                      /             \
                     /               \
                    v                 v
             +-------------+   +-------------+
             | Connector 1 |   | Connector 2 |
             +-------------+   +-------------+
                    |                 |
                    v                 v
               PostgreSQL        PostgreSQL
               database1         database2
                    \                 /
                     \               /
                      v             v
                  +----------------------+
                  | Result Merger        |
                  | Result Encoder       |
                  +----------------------+
                             |
                             v
                       SQL CLIENT
```

## 5.1 Gateway Layer

Responsibilities:

- Accept client connections.
- Implement PostgreSQL frontend/backend protocol.
- Handle startup messages.
- Manage client sessions.
- Authenticate clients.
- Handle query requests.
- Return PostgreSQL-compatible results and errors.

Recommended package:

`internal/gateway`

## 5.2 Parser Layer

Responsibilities:

- Parse SQL statements.
- Generate an Abstract Syntax Tree (AST).
- Identify SELECT statements.
- Extract table references.
- Extract JOIN conditions.
- Extract WHERE, ORDER BY, GROUP BY, and LIMIT clauses.
- Reject unsupported SQL constructs.

Recommended library:

`github.com/pganalyze/pg_query_go/v5`

The parser provides PostgreSQL SQL parsing capabilities. PG CrossDB will implement its own alias resolution and execution semantics.

## 5.3 Catalog Layer

The catalog maintains registered database aliases and their metadata.

Example:

```text
database1
  |
  +-- PostgreSQL connection
  +-- public schema
  +-- users table
  +-- customers table

database2
  |
  +-- PostgreSQL connection
  +-- public schema
  +-- orders table
  +-- payments table
```

Responsibilities:

- Resolve database aliases.
- Resolve schemas and tables.
- Retrieve column metadata.
- Retrieve data types.
- Cache metadata.
- Refresh metadata when required.

## 5.4 Validator Layer

Responsibilities:

- Validate database aliases.
- Validate table existence.
- Validate column references.
- Validate join conditions.
- Validate supported SQL features.
- Detect ambiguous column references.
- Check type compatibility.
- Return meaningful SQL errors.

## 5.5 Logical Planner

Convert the validated SQL AST into a logical execution plan.

Example:

```sql
SELECT u.name, o.total_amount
FROM database1.users u
JOIN database2.orders o
    ON u.id = o.user_id
WHERE u.status = 'active';
```

Logical plan:

```text
Projection
  |
  +-- name
  +-- total_amount
       |
       v
      Filter
       |
       v
     Hash Join
       |
       +-- Scan database1.users
       |
       +-- Scan database2.orders
```

## 5.6 Physical Planner

Select physical execution operations.

Initial operators:

- Table Scan
- Remote Scan
- Filter
- Projection
- Nested Loop Join
- Hash Join
- Limit
- Sort

## 5.7 Connector Layer

Responsibilities:

- Connect to remote PostgreSQL instances.
- Maintain connection pools.
- Execute generated SQL.
- Retrieve rows and metadata.
- Handle connection failures.
- Support query cancellation and timeouts.
- Close resources correctly.

Recommended library:

`github.com/jackc/pgx/v5`

## 5.8 Distributed Executor

Responsibilities:

- Execute remote scans.
- Execute remote filters.
- Fetch data in batches.
- Perform local joins.
- Merge results.
- Apply sorting and aggregation.
- Enforce memory and execution limits.
- Propagate cancellation.

## 5.9 Result Layer

Responsibilities:

- Convert internal values into PostgreSQL-compatible data types.
- Generate RowDescription messages.
- Generate DataRow messages.
- Return command completion.
- Return errors in PostgreSQL protocol format.

---

# 6. Technology Stack

| Component | Technology |
|---|---|
| Programming Language | Go |
| PostgreSQL Driver | pgx v5 |
| PostgreSQL Wire Protocol | pgproto3 |
| SQL Parser | pg_query_go v5 |
| Configuration | YAML |
| Connection Pooling | pgxpool |
| Logging | Go slog |
| Testing | Go testing |
| Metrics | Prometheus-compatible metrics |
| Database | PostgreSQL 16+ |
| Build | Go toolchain |

### Core Dependencies

```bash
go get github.com/jackc/pgx/v5
go get github.com/jackc/pgproto3/v2
go get github.com/pganalyze/pg_query_go/v5
go get gopkg.in/yaml.v3
```

Use compatible dependency versions and commit `go.mod` and `go.sum`.

---

# 7. Project Structure

Recommended repository structure:

```text
pg-crossdb/
│
├── cmd/
│   └── crossdb/
│       └── main.go
│
├── config/
│   ├── config.go
│   └── databases.yaml
│
├── internal/
│   │
│   ├── gateway/
│   │   ├── server.go
│   │   ├── protocol.go
│   │   ├── session.go
│   │   └── auth.go
│   │
│   ├── parser/
│   │   ├── parser.go
│   │   ├── ast.go
│   │   └── statement.go
│   │
│   ├── catalog/
│   │   ├── catalog.go
│   │   ├── database.go
│   │   ├── metadata.go
│   │   └── cache.go
│   │
│   ├── validator/
│   │   ├── validator.go
│   │   ├── table.go
│   │   └── column.go
│   │
│   ├── planner/
│   │   ├── logical.go
│   │   ├── physical.go
│   │   ├── operators.go
│   │   └── plan.go
│   │
│   ├── optimizer/
│   │   ├── optimizer.go
│   │   ├── pushdown.go
│   │   ├── join_order.go
│   │   └── cost.go
│   │
│   ├── connector/
│   │   ├── postgres.go
│   │   ├── pool.go
│   │   └── metadata.go
│   │
│   ├── executor/
│   │   ├── executor.go
│   │   ├── scan.go
│   │   ├── filter.go
│   │   ├── projection.go
│   │   ├── nested_loop_join.go
│   │   ├── hash_join.go
│   │   ├── sort.go
│   │   └── aggregate.go
│   │
│   ├── result/
│   │   ├── encoder.go
│   │   └── types.go
│   │
│   └── telemetry/
│       ├── logger.go
│       └── metrics.go
│
├── tests/
│   ├── unit/
│   ├── integration/
│   └── queries/
│
├── examples/
│   ├── cross_database_join.sql
│   └── databases.example.yaml
│
├── docs/
│   ├── architecture.md
│   ├── query-planner.md
│   └── wire-protocol.md
│
├── .gitignore
├── Makefile
├── go.mod
├── go.sum
└── README.md
```

Keep components independent. Avoid placing parser, planner, connector, and execution logic inside a single file or package.

---

# 8. Database Configuration

PG CrossDB will use YAML configuration for registering remote database connections.

File: `config/databases.yaml`

```yaml
server:
  host: "127.0.0.1"
  port: 55432
  max_connections: 100
  query_timeout: 60s
  read_only: true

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

### Configuration Rules

1. Every database must have a unique alias.
2. Database passwords must not be stored in YAML.
3. Passwords must be loaded from environment variables or a secrets manager.
4. Each database must have an independent connection pool.
5. Connection settings must be validated during startup.
6. Invalid configurations must return descriptive errors.
7. The engine must fail startup when required database connections cannot be initialized.

### Environment Variables

Windows PowerShell:

```powershell
$env:CROSSDB_DB1_PASSWORD="your_password"
$env:CROSSDB_DB2_PASSWORD="your_password"
```

Linux:

```bash
export CROSSDB_DB1_PASSWORD="your_password"
export CROSSDB_DB2_PASSWORD="your_password"
```

Do not commit actual passwords or secrets to Git.

---

# 9. SQL Syntax and Query Semantics

## 9.1 Basic SELECT

```sql
SELECT *
FROM database1.users;
```

## 9.2 Cross-Database INNER JOIN

```sql
SELECT
    u.id,
    u.name,
    o.order_id
FROM database1.users u
INNER JOIN database2.orders o
    ON u.id = o.user_id;
```

## 9.3 Cross-Database LEFT JOIN

```sql
SELECT
    u.id,
    u.name,
    o.order_id
FROM database1.users u
LEFT JOIN database2.orders o
    ON u.id = o.user_id;
```

## 9.4 WHERE Clause

```sql
SELECT
    u.id,
    u.name
FROM database1.users u
WHERE u.status = 'active';
```

## 9.5 Multiple Database JOIN

```sql
SELECT
    u.name,
    o.order_id,
    p.payment_status
FROM database1.users u
JOIN database2.orders o
    ON u.id = o.user_id
JOIN database3.payments p
    ON o.order_id = p.order_id;
```

## 9.6 ORDER BY and LIMIT

```sql
SELECT
    u.name,
    o.total_amount
FROM database1.users u
JOIN database2.orders o
    ON u.id = o.user_id
ORDER BY o.total_amount DESC
LIMIT 10;
```

## 9.7 GROUP BY

```sql
SELECT
    u.id,
    u.name,
    COUNT(o.order_id) AS total_orders,
    SUM(o.total_amount) AS total_spent
FROM database1.users u
LEFT JOIN database2.orders o
    ON u.id = o.user_id
GROUP BY
    u.id,
    u.name;
```

## 9.8 Database and Schema Resolution

PG CrossDB will use the following convention:

```sql
database_alias.table_name
```

The alias identifies a registered database, while the configured default schema identifies the schema when one is not explicitly supplied.

For example:

```sql
database1.users
```

can resolve to:

```text
Database alias: database1
Schema:         public
Table:          users
```

For explicit schema qualification, the engine may support:

```sql
database1.public.users
```

The parser and resolver must distinguish these references from ordinary PostgreSQL schema-qualified names.

A registered database alias takes precedence over a matching schema name in the two-part form. This behavior must be documented to avoid ambiguity.

---

# 10. Query Execution Lifecycle

Every query should pass through a predictable execution pipeline.

### Step 1: Client Connection

The client connects to:

```text
127.0.0.1:55432
```

Example:

```bash
psql -h localhost -p 55432 -U crossdb -d crossdb
```

### Step 2: Receive SQL

```sql
SELECT u.name, o.total_amount
FROM database1.users u
JOIN database2.orders o
    ON u.id = o.user_id;
```

### Step 3: Parse SQL

Convert the SQL statement into an AST.

### Step 4: Resolve Database Aliases

Resolve:

```text
database1.users
database2.orders
```

into catalog entries and source metadata.

### Step 5: Validate Query

Check:

- Database existence
- Table existence
- Column existence
- Join compatibility
- Supported operators
- Data type compatibility

### Step 6: Build Logical Plan

Create a relational algebra representation.

### Step 7: Optimize Query

Apply safe optimization rules:

- Projection pushdown
- Predicate pushdown
- LIMIT pushdown where semantically valid
- Join ordering
- Remote execution where possible

### Step 8: Build Physical Plan

Choose between:

- Remote scan
- Nested loop join
- Hash join
- Merge join (future)

### Step 9: Distributed Execution

Execute the plan using remote database connections and local execution operators.

### Step 10: Merge Results

Combine records, apply remaining operators, and construct the final result set.

### Step 11: Return Result

Encode the result into PostgreSQL wire protocol messages and send it to the client.

---

# 11. Query Optimizer

The optimizer is one of the most important components of PG CrossDB.

A poorly optimized cross-database query can transfer millions of records over the network unnecessarily.

## 11.1 Projection Pushdown

Only request the columns required by the query.

## 11.2 Predicate Pushdown

Push filters to the source database when the expression can be evaluated there without changing SQL semantics.

## 11.3 Join Pushdown

When multiple tables belong to the same remote database, evaluate whether the JOIN can execute remotely.

## 11.4 Join Ordering

For queries involving multiple databases, choose an execution order based on:

- Estimated row counts
- Table sizes
- Available indexes
- Filter selectivity
- Network transfer estimates
- Available memory

## 11.5 Cost Estimation

Initial cost estimation should consider:

```text
Total Cost =
    Remote Scan Cost
  + Network Transfer Cost
  + Local CPU Cost
  + Join Cost
  + Memory Cost
```

These estimates should guide decisions rather than assume that the smallest table is always the best starting point.

---

# 12. Distributed Execution Engine

The executor will process the physical plan using independent execution operators.

## 12.1 Table Scan

Fetch records from a remote database.

## 12.2 Filter

Apply WHERE conditions.

## 12.3 Projection

Select required output columns.

## 12.4 Hash Join

Initial implementation for cross-database equality joins.

Example:

```sql
SELECT *
FROM database1.users u
JOIN database2.orders o
    ON u.id = o.user_id;
```

Expected execution:

1. Scan the selected input.
2. Build a hash table using the join key.
3. Scan the other input.
4. Probe the hash table.
5. Emit matching rows.

The planner should select the build side based on estimated size and available memory.

## 12.5 Nested Loop Join

Useful for small inputs and selected join conditions.

## 12.6 Memory Management

The executor must:

- Track memory consumption.
- Enforce configurable query memory limits.
- Avoid unbounded buffering.
- Support cancellation.
- Close remote cursors and connections correctly.

Disk spilling for large joins is a later milestone.

---

# 13. PostgreSQL Wire Protocol

PG CrossDB must communicate using the PostgreSQL frontend/backend protocol.

This enables existing PostgreSQL-compatible tools to connect without requiring a custom client library.

Recommended library:

```text
github.com/jackc/pgproto3/v2
```

## Initial Protocol Scope

Implement in stages:

1. Startup message handling.
2. Authentication.
3. Parameter status.
4. Backend key data.
5. Simple Query protocol.
6. RowDescription.
7. DataRow.
8. CommandComplete.
9. ReadyForQuery.
10. ErrorResponse.

## Later Protocol Scope

- Extended Query protocol.
- Parse and Bind.
- Describe and Execute.
- Sync and Flush.
- Prepared statements.
- Cancellation.
- TLS.
- SCRAM-SHA-256 authentication.
- Transaction/session compatibility.

**Important:** A TCP listener alone is not a PostgreSQL server. The gateway is considered PostgreSQL-compatible only after the required protocol messages and session behavior are implemented and tested with real PostgreSQL clients.

---

# 14. Development Setup

## 14.1 Prerequisites

- Go 1.23 or a compatible newer version.
- PostgreSQL 16 or newer.
- Git.
- psql client.
- Windows, Linux, or macOS.

## 14.2 Create Project

```bash
mkdir pg-crossdb
cd pg-crossdb

go mod init github.com/surajvsk/pg-crossdb
```

## 14.3 Install Dependencies

```bash
go get github.com/jackc/pgx/v5
go get github.com/jackc/pgproto3/v2
go get github.com/pganalyze/pg_query_go/v5
go get gopkg.in/yaml.v3
```

## 14.4 Create Test Databases

Connect to your local PostgreSQL instance:

```bash
psql -h localhost -p 5433 -U postgres
```

Create the databases:

```sql
CREATE DATABASE database1;
CREATE DATABASE database2;
```

Create the test tables in `database1`:

```sql
CREATE TABLE users (
    id BIGINT PRIMARY KEY,
    name VARCHAR(100),
    email VARCHAR(150),
    status VARCHAR(20)
);

INSERT INTO users (id, name, email, status)
VALUES
    (1, 'Rahul', 'rahul@example.com', 'active'),
    (2, 'Amit', 'amit@example.com', 'active'),
    (3, 'Neha', 'neha@example.com', 'inactive');
```

Create the test table in `database2`:

```sql
CREATE TABLE orders (
    order_id BIGINT PRIMARY KEY,
    user_id BIGINT,
    total_amount NUMERIC(12,2)
);

INSERT INTO orders (order_id, user_id, total_amount)
VALUES
    (101, 1, 5000.00),
    (102, 2, 2500.00),
    (103, 1, 1500.00);
```

## 14.5 Configure Databases

Create:

```text
config/databases.yaml
```

Add both database connections using port `5433` for this local development environment.

## 14.6 Build Project

```bash
go build -o crossdb ./cmd/crossdb
```

On Windows PowerShell:

```powershell
go build -o crossdb.exe ./cmd/crossdb
```

## 14.7 Run the Server

```bash
go run ./cmd/crossdb
```

Expected server log after gateway implementation:

```text
PG CrossDB starting...
Configuration loaded.
Database database1 connected.
Database database2 connected.
PostgreSQL gateway listening on 127.0.0.1:55432
```

The above is the intended startup output, not a claim that the implementation is already complete.

## 14.8 Connect Using psql

```bash
psql -h localhost -p 55432 -U crossdb -d crossdb
```

Execute:

```sql
SELECT
    u.name,
    o.order_id,
    o.total_amount
FROM database1.users u
JOIN database2.orders o
    ON u.id = o.user_id;
```

Expected result:

```text
 name  | order_id | total_amount
-------+----------+-------------
 Rahul |      101 |      5000.00
 Rahul |      103 |      1500.00
 Amit  |      102 |      2500.00
```

This result is the initial end-to-end acceptance target.

---

# 15. Implementation Roadmap

Development must happen incrementally. Each phase should have working code and tests before moving to the next phase.

## Phase 1: Project Foundation

**Objective:** Establish the core Go application.

Tasks:

- [ ] Initialize Go module.
- [ ] Create project folder structure.
- [ ] Implement YAML configuration loader.
- [ ] Implement configuration validation.
- [ ] Implement environment-based password loading.
- [ ] Implement PostgreSQL connection manager.
- [ ] Implement independent connection pools.
- [ ] Implement database health checks.
- [ ] Add structured logging.
- [ ] Add unit tests.

Acceptance criteria:

- Both configured databases connect successfully.
- Incorrect configuration returns meaningful errors.
- Database credentials are not exposed in logs.

## Phase 2: PostgreSQL Gateway

**Objective:** Accept PostgreSQL client connections.

Tasks:

- [ ] Implement TCP server.
- [ ] Implement PostgreSQL startup message handling.
- [ ] Implement authentication.
- [ ] Implement session management.
- [ ] Implement simple Query protocol.
- [ ] Implement result messages.
- [ ] Implement error responses.
- [ ] Implement connection cleanup.
- [ ] Test using psql.

Acceptance criteria:

A PostgreSQL client can connect to PG CrossDB and execute a basic supported query through the gateway.

## Phase 3: SQL Parser and Catalog

**Objective:** Understand cross-database SQL.

Tasks:

- [ ] Integrate PostgreSQL SQL parser.
- [ ] Generate AST.
- [ ] Extract table references.
- [ ] Resolve database aliases.
- [ ] Resolve schemas and tables.
- [ ] Retrieve remote table metadata.
- [ ] Retrieve column metadata.
- [ ] Implement SQL validation.
- [ ] Implement descriptive errors.

Acceptance criteria:

The engine correctly resolves `database1.users` and `database2.orders` into their configured remote database tables.

## Phase 4: Basic Query Execution

**Objective:** Execute queries against individual and multiple databases.

Tasks:

- [ ] Implement remote table scan.
- [ ] Implement result iteration.
- [ ] Implement projection.
- [ ] Implement filter.
- [ ] Implement nested loop join.
- [ ] Implement hash join.
- [ ] Implement INNER JOIN.
- [ ] Implement LEFT JOIN.
- [ ] Implement result merging.
- [ ] Add integration tests.

Acceptance criteria:

A cross-database INNER JOIN and LEFT JOIN return correct results through psql.

## Phase 5: Query Optimizer

**Objective:** Improve execution efficiency.

Tasks:

- [ ] Implement projection pushdown.
- [ ] Implement predicate pushdown.
- [ ] Implement safe LIMIT pushdown.
- [ ] Implement row-count estimates.
- [ ] Implement basic cost estimation.
- [ ] Implement join ordering.
- [ ] Implement remote join pushdown where possible.
- [ ] Add EXPLAIN support.

Acceptance criteria:

The optimizer reduces unnecessary remote data transfer without changing query results.

## Phase 6: Advanced SQL Features

**Objective:** Expand SQL compatibility.

Tasks:

- [ ] ORDER BY.
- [ ] GROUP BY.
- [ ] HAVING.
- [ ] COUNT.
- [ ] SUM.
- [ ] AVG.
- [ ] MIN.
- [ ] MAX.
- [ ] DISTINCT.
- [ ] Multiple JOINs.
- [ ] Subqueries.
- [ ] Common Table Expressions.
- [ ] Extended Query protocol.
- [ ] Prepared statements.

Acceptance criteria:

Each supported SQL feature has dedicated correctness and integration tests.

## Phase 7: Production Readiness

**Objective:** Prepare the engine for controlled production deployments.

Tasks:

- [ ] TLS support.
- [ ] Secure client authentication.
- [ ] Query cancellation.
- [ ] Query timeout enforcement.
- [ ] Memory limits.
- [ ] Connection limits.
- [ ] Backpressure.
- [ ] Metrics.
- [ ] Query tracing.
- [ ] Graceful shutdown.
- [ ] Docker support.
- [ ] Load testing.
- [ ] Security testing.
- [ ] Production documentation.

Acceptance criteria:

The engine operates within defined resource limits, handles failures predictably, and exposes useful operational metrics.

---

# 16. Testing Strategy

Testing is mandatory for every major component.

## 16.1 Unit Tests

Test:

- SQL parsing.
- Alias resolution.
- Catalog lookups.
- Column validation.
- Query planning.
- Cost estimation.
- Join algorithms.
- Result encoding.

## 16.2 Integration Tests

Use two or more PostgreSQL databases.

Test:

- Single database SELECT.
- Cross-database SELECT.
- INNER JOIN.
- LEFT JOIN.
- WHERE pushdown.
- NULL handling.
- Duplicate join keys.
- Empty result sets.
- Missing tables.
- Invalid columns.
- Remote connection failure.

## 16.3 Query Correctness

Compare PG CrossDB results against a trusted reference implementation using equivalent source data.

Pay special attention to:

- NULL semantics.
- Numeric precision.
- Timestamp and timezone behavior.
- Text collation.
- Type conversion.
- Duplicate rows.
- LEFT JOIN behavior.

## 16.4 Performance Tests

Measure:

- Query execution time.
- Remote database execution time.
- Rows fetched.
- Bytes transferred.
- Join execution time.
- Peak memory consumption.
- Connection pool utilization.

## 16.5 Concurrency Tests

Test multiple simultaneous client connections and queries.

Run Go race detection:

```bash
go test -race ./...
```

Run all tests:

```bash
go test ./...
```

---

# 17. Security

Security must be designed into the engine from the beginning.

Required controls:

1. Never store plaintext passwords in source code.
2. Use environment variables or secret managers.
3. Authenticate clients connecting to the gateway.
4. Support TLS for production connections.
5. Validate database aliases and table references.
6. Use parameterized queries wherever possible.
7. Avoid constructing remote SQL from untrusted strings.
8. Apply per-client connection limits.
9. Apply query execution timeouts.
10. Apply memory and resource limits.
11. Prevent unauthorized database access.
12. Avoid logging passwords, tokens, or sensitive row contents.

## Read-Only MVP

The first version should only permit supported SELECT operations.

Do not assume that checking whether a query starts with `SELECT` is sufficient. Validation must inspect the parsed statement and reject unsupported or potentially mutating operations, including unsupported statement combinations.

Use restricted PostgreSQL accounts for remote database connections wherever possible.

---

# 18. Performance and Scalability

PG CrossDB should avoid unnecessary network transfers.

### Important design principles

- Push filters to remote databases.
- Fetch only required columns.
- Use batch-based data retrieval.
- Reuse connection pools.
- Avoid loading entire tables into memory.
- Prefer remote joins when both tables are available on the same source and pushdown is semantically safe.
- Choose hash join build sides using estimates and memory limits.
- Cancel unnecessary remote work.
- Apply query-level timeouts.

### Future performance enhancements

- Parallel remote scans.
- Adaptive query execution.
- Disk-based hash joins.
- Statistics collection.
- Metadata caching.
- Distributed query scheduling.
- Query plan caching.
- Cost-based join reordering.

---

# 19. Limitations and Design Considerations

## 19.1 Transaction Consistency

Separate PostgreSQL databases do not automatically share a single transaction snapshot.

The MVP will not guarantee a globally consistent snapshot across multiple remote databases.

Results may reflect different points in time when source databases are changing concurrently.

## 19.2 Network Failures

A remote database may become unavailable during query execution.

The engine must:

- Detect failures.
- Cancel dependent execution work.
- Release resources.
- Return meaningful errors.
- Avoid silently returning incomplete results.

## 19.3 Data Type Compatibility

PostgreSQL data types may require conversion when values are exchanged between remote databases.

The engine must explicitly handle supported types and reject unsupported conversions rather than silently changing values.

## 19.4 Memory Constraints

Hash joins may consume substantial memory.

The executor must enforce memory limits. Large-query disk spilling will be implemented in a later phase.

## 19.5 SQL Compatibility

PG CrossDB is not initially intended to be a complete PostgreSQL replacement.

It will support a clearly documented subset of PostgreSQL SQL and progressively expand that subset.

---

# 20. Future Roadmap

After the PostgreSQL MVP, the architecture should support additional database engines.

Potential future connectors:

- MySQL
- MariaDB
- SQL Server
- Oracle
- SQLite

Long-term capabilities:

- Cross-database and cross-engine JOINs.
- Distributed aggregations.
- Parallel query execution.
- Cost-based optimizer.
- EXPLAIN ANALYZE.
- Query monitoring dashboard.
- Connection and database management UI.
- Role-based access control.
- Multi-tenant gateway.
- Query audit logs.
- Docker and Kubernetes deployments.
- Cloud-hosted PG CrossDB service.

The connector interface should be designed so that new database engines can be added without rewriting the planner or executor.

---

# 21. Contribution Guidelines

Contributions should follow these principles:

- Keep components modular.
- Write unit tests for new functionality.
- Add integration tests for SQL features.
- Avoid unnecessary abstractions.
- Keep query execution predictable.
- Document unsupported SQL features.
- Never commit credentials.
- Use meaningful error messages.
- Run formatting and tests before submitting changes.

Format Go code:

```bash
gofmt -w .
```

Run tests:

```bash
go test ./...
```

Run static analysis:

```bash
go vet ./...
```

---

# 22. License

Choose and add an open-source license before publishing the repository publicly.

---

# 23. Initial MVP Definition

The first public milestone should be **PG CrossDB v0.1.0**.

| Feature | v0.1.0 |
|---|---|
| Multiple PostgreSQL connections | Required |
| Database aliases | Required |
| PostgreSQL client connectivity | Required |
| SELECT | Required |
| Cross-database INNER JOIN | Required |
| Cross-database LEFT JOIN | Required |
| WHERE | Required |
| Projection | Required |
| Hash Join | Required |
| Nested Loop Join | Required |
| Connection pooling | Required |
| Query timeout | Required |
| Error handling | Required |
| GROUP BY | Later |
| ORDER BY | Later |
| Subqueries | Later |
| Distributed writes | Not included |
| Distributed transactions | Not included |
| MySQL connector | Future |

## Final MVP Acceptance Query

The following query must execute successfully from an ordinary PostgreSQL client connected to PG CrossDB:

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

Expected behavior:

1. The client connects to the PG CrossDB gateway.
2. The engine parses the SQL.
3. The catalog resolves both database aliases.
4. The validator checks the tables and columns.
5. The optimizer generates an execution plan.
6. Remote scans execute against the respective PostgreSQL databases.
7. The executor performs the cross-database JOIN.
8. The result encoder returns PostgreSQL-compatible rows.
9. The client receives the result as if it queried a single database.

---

# Project Vision

PG CrossDB aims to make cross-database SQL execution simple, transparent, and efficient.

**One connection. Multiple databases. One SQL query.**

The initial priority is not to support every PostgreSQL feature. It is to build a reliable, modular, and performant cross-database query engine with correct SQL semantics and a genuine PostgreSQL-compatible client interface.

Build the foundation correctly first, then expand the query engine and database connector ecosystem incrementally.