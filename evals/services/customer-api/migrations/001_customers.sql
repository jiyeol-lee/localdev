CREATE TABLE customers (
    id integer GENERATED ALWAYS AS IDENTITY PRIMARY KEY,
    email text NOT NULL UNIQUE
);
CREATE TABLE migrations (name text PRIMARY KEY);
INSERT INTO migrations VALUES ('001_customers.sql');
