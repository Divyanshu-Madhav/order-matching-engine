-- Schema for orders, trades, and executions.

CREATE TABLE IF NOT EXISTS orders (
    order_id     BIGINT PRIMARY KEY,
    symbol       TEXT        NOT NULL,
    side         TEXT        NOT NULL CHECK (side IN ('BUY','SELL')),
    type         TEXT        NOT NULL CHECK (type IN ('LIMIT','MARKET')),
    price        NUMERIC(20,8),
    quantity     BIGINT      NOT NULL,
    remaining    BIGINT      NOT NULL,
    status       TEXT        NOT NULL,    -- NEW | PARTIAL | FILLED | CANCELLED
    created_at   TIMESTAMPTZ NOT NULL DEFAULT now(),
    updated_at   TIMESTAMPTZ NOT NULL DEFAULT now()
);
CREATE INDEX IF NOT EXISTS idx_orders_symbol_status ON orders(symbol, status);

CREATE TABLE IF NOT EXISTS trades (
    trade_id        BIGSERIAL PRIMARY KEY,
    symbol          TEXT        NOT NULL,
    buy_order_id    BIGINT      NOT NULL,
    sell_order_id   BIGINT      NOT NULL,
    price           NUMERIC(20,8) NOT NULL,
    quantity        BIGINT      NOT NULL,
    executed_at     TIMESTAMPTZ NOT NULL DEFAULT now()
);
CREATE INDEX IF NOT EXISTS idx_trades_symbol_time ON trades(symbol, executed_at DESC);

CREATE TABLE IF NOT EXISTS executions (
    execution_id BIGSERIAL PRIMARY KEY,
    order_id     BIGINT      NOT NULL REFERENCES orders(order_id),
    trade_id     BIGINT      NOT NULL REFERENCES trades(trade_id),
    role         TEXT        NOT NULL CHECK (role IN ('MAKER','TAKER')),
    quantity     BIGINT      NOT NULL,
    created_at   TIMESTAMPTZ NOT NULL DEFAULT now()
);
