import pg from "pg";

const { Pool } = pg;

// Connect to PG CrossDB just like a standard PostgreSQL database (default port: 55432)
const crossdb = new Pool({
  host: process.env.CROSSDB_HOST || "127.0.0.1", // use "crossdb" inside the same Docker Compose network
  port: Number(process.env.CROSSDB_PORT || 55432),
  user: process.env.CROSSDB_USER || "crossdb",
  database: process.env.CROSSDB_DATABASE || "crossdb",
  // password: process.env.CROSSDB_GATEWAY_PASSWORD, // uncomment if gateway auth is enabled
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

// Example 2: Cross-database LEFT JOIN + GROUP BY analytics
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

try {
  console.log("Active user orders:");
  console.table(await getActiveUserOrders("active"));

  console.log("User spend summary:");
  console.table(await getUserSpendSummary());
} finally {
  await crossdb.end();
}
