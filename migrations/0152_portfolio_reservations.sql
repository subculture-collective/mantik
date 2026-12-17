CREATE TABLE IF NOT EXISTS mantik_portfolio_reservations (
    portfolio_id text NOT NULL CHECK (portfolio_id <> ''),
    seq bigint NOT NULL CHECK (seq >= 0),
    stock_book_id text NOT NULL CHECK (stock_book_id <> ''),
    kalshi_book_id text NOT NULL CHECK (kalshi_book_id <> ''),
    record jsonb NOT NULL CHECK (jsonb_typeof(record) = 'object'),
    PRIMARY KEY (portfolio_id, seq),
    CHECK (stock_book_id <> kalshi_book_id)
);
CREATE UNIQUE INDEX IF NOT EXISTS mantik_portfolio_reservations_stock_binding
ON mantik_portfolio_reservations(stock_book_id) WHERE seq = 0;
CREATE UNIQUE INDEX IF NOT EXISTS mantik_portfolio_reservations_kalshi_binding
ON mantik_portfolio_reservations(kalshi_book_id) WHERE seq = 0;
CREATE OR REPLACE FUNCTION mantik_portfolio_reservations_immutable() RETURNS trigger LANGUAGE plpgsql AS $$
BEGIN RAISE EXCEPTION 'portfolio reservations are append-only'; END; $$;
DROP TRIGGER IF EXISTS portfolio_reservations_immutable ON mantik_portfolio_reservations;
CREATE TRIGGER portfolio_reservations_immutable BEFORE UPDATE OR DELETE OR TRUNCATE ON mantik_portfolio_reservations
FOR EACH STATEMENT EXECUTE FUNCTION mantik_portfolio_reservations_immutable();
