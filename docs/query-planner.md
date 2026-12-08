# Query Planner & Optimizer

## Logical-to-Physical Lowering

- **Table Scans**: Lowered to `PhysicalRemoteScan` with double-quoted PostgreSQL identifiers (`"schema"."table"`) and parameterized remote predicates (`$1`, `$2`, ...).
- **Joins**: Equi-joins (`leftCol = rightCol`) lower to `PhysicalHashJoin` (building on the right side, probing from the left); non-equi joins lower to `PhysicalNestedLoopJoin`.
- **Aggregations**: Queries with `GROUP BY`, `HAVING`, or aggregate functions (`COUNT`, `SUM`, `AVG`, `MIN`, `MAX`) lower to `PhysicalAggregate` using exact `big.Rat` arithmetic for `SUM`/`AVG`.

## Optimization Passes (`internal/optimizer`)

1. **Predicate Pushdown**: Single-table `WHERE` conjuncts are pushed into `LogicalScan.RemoteFilter`. For `LEFT JOIN`, only left-side predicates are pushed; right-side predicates remain in a local `Filter` above the join to preserve SQL outer-join `NULL` semantics.
2. **Projection Pushdown**: Remote `SELECT` lists are pruned to only the columns referenced by `SELECT`, `WHERE` (unpushed), `JOIN ON`, `GROUP BY`, `HAVING`, and `ORDER BY`.
3. **Safe `LIMIT` Pushdown**: Direct single-table scans without local `Sort` or `Join` push `LIMIT (+ OFFSET)` directly into the remote SQL.
4. **Cost-Based Join Ordering**: Estimates row counts, filter selectivity, network transfer bytes, and memory cost. For `INNER JOIN`, places the smaller estimated side on the `HashJoin` build (right) side. `LEFT JOIN` order is never swapped.

Use `EXPLAIN <query>` from any PostgreSQL client to inspect the physical plan, remote SQL statements, and cost estimate.
