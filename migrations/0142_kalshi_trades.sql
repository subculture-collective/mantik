CREATE TABLE IF NOT EXISTS mantik_kalshi_trades (
  trade_id text PRIMARY KEY,
  market_ticker text NOT NULL,
  series_ticker text NOT NULL,
  created_at timestamptz NOT NULL,
  yes_price text NOT NULL,
  no_price text NOT NULL,
  count text NOT NULL,
  taker_side text NOT NULL CHECK (taker_side IN ('yes','no')),
  original text NOT NULL,
  page_sha256 text NOT NULL,
  observed_at timestamptz NOT NULL
);
CREATE INDEX IF NOT EXISTS mantik_kalshi_trades_market_time ON mantik_kalshi_trades(market_ticker, created_at, trade_id);
CREATE INDEX IF NOT EXISTS mantik_kalshi_trades_series_time ON mantik_kalshi_trades(series_ticker, created_at);
CREATE OR REPLACE FUNCTION mantik_kalshi_append_only() RETURNS trigger LANGUAGE plpgsql AS $$
BEGIN RAISE EXCEPTION 'Kalshi source records are append-only'; END; $$;
CREATE OR REPLACE FUNCTION mantik_kalshi_no_truncate() RETURNS trigger LANGUAGE plpgsql AS $$
BEGIN RAISE EXCEPTION 'Kalshi source records cannot be truncated'; END; $$;
DROP TRIGGER IF EXISTS mantik_kalshi_trades_append_only ON mantik_kalshi_trades;
CREATE TRIGGER mantik_kalshi_trades_append_only BEFORE UPDATE OR DELETE ON mantik_kalshi_trades FOR EACH ROW EXECUTE FUNCTION mantik_kalshi_append_only();
DROP TRIGGER IF EXISTS mantik_kalshi_trades_no_truncate ON mantik_kalshi_trades;
CREATE TRIGGER mantik_kalshi_trades_no_truncate BEFORE TRUNCATE ON mantik_kalshi_trades EXECUTE FUNCTION mantik_kalshi_no_truncate();
