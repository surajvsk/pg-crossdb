-- Seed script matching README Section 14.4
CREATE DATABASE database1;
CREATE DATABASE database2;

\connect database1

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

\connect database2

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
