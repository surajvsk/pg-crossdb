-- PG CrossDB v0.1.0 Acceptance Query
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
