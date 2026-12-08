-- #3707: an agent app may order jobs with its own app token. One row per app
-- counts its orders in the current one-minute window; the order's transaction
-- locks the row, so every replica counts against the same row. Additive.
CREATE TABLE app_order_limits (
    azp UUID PRIMARY KEY,
    window_start TIMESTAMPTZ NOT NULL,
    orders INT NOT NULL
);
