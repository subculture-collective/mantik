CREATE TABLE IF NOT EXISTS mantik_kalshi_results (
  market_ticker text PRIMARY KEY,
  observed_at timestamptz NOT NULL,
  recorded_at timestamptz NOT NULL DEFAULT clock_timestamp(),
  outcome text NOT NULL CHECK (outcome IN ('yes','no','unscored')),
  reason text NOT NULL,
  settled_at timestamptz,
  source text NOT NULL CHECK (source IN ('markets','historical')),
  original text NOT NULL,
  sha256 text NOT NULL CHECK (sha256 ~ '^[0-9a-f]{64}$'),
  CHECK ((outcome = 'unscored') = (reason <> '')),
  CHECK (outcome = 'unscored' OR (settled_at IS NOT NULL AND settled_at <= observed_at)),
  CHECK (observed_at <= recorded_at)
);
CREATE TABLE IF NOT EXISTS mantik_kalshi_result_watches (
  market_ticker text NOT NULL,
  reason text NOT NULL CHECK (reason IN ('position','intent','forecast')),
  close_time timestamptz NOT NULL,
  recorded_at timestamptz NOT NULL DEFAULT clock_timestamp(),
  PRIMARY KEY(market_ticker, reason, close_time)
);
CREATE INDEX IF NOT EXISTS mantik_kalshi_result_watches_close ON mantik_kalshi_result_watches(close_time);
DROP TRIGGER IF EXISTS mantik_kalshi_results_append_only ON mantik_kalshi_results;
CREATE TRIGGER mantik_kalshi_results_append_only BEFORE UPDATE OR DELETE ON mantik_kalshi_results FOR EACH ROW EXECUTE FUNCTION mantik_kalshi_append_only();
DROP TRIGGER IF EXISTS mantik_kalshi_results_no_truncate ON mantik_kalshi_results;
CREATE TRIGGER mantik_kalshi_results_no_truncate BEFORE TRUNCATE ON mantik_kalshi_results FOR EACH STATEMENT EXECUTE FUNCTION mantik_kalshi_no_truncate();
DROP TRIGGER IF EXISTS mantik_kalshi_result_watches_append_only ON mantik_kalshi_result_watches;
CREATE TRIGGER mantik_kalshi_result_watches_append_only BEFORE UPDATE OR DELETE ON mantik_kalshi_result_watches FOR EACH ROW EXECUTE FUNCTION mantik_kalshi_append_only();
DROP TRIGGER IF EXISTS mantik_kalshi_result_watches_no_truncate ON mantik_kalshi_result_watches;
CREATE TRIGGER mantik_kalshi_result_watches_no_truncate BEFORE TRUNCATE ON mantik_kalshi_result_watches FOR EACH STATEMENT EXECUTE FUNCTION mantik_kalshi_no_truncate();
