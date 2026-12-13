CREATE TABLE IF NOT EXISTS mantik_kalshi_history_check_runs (
  id text PRIMARY KEY,
  recipe_identity text NOT NULL,
  started_at timestamptz NOT NULL
);
CREATE TABLE IF NOT EXISTS mantik_kalshi_history_checks (
  id text PRIMARY KEY REFERENCES mantik_kalshi_history_check_runs(id),
  recipe_identity text NOT NULL,
  finished_at timestamptz NOT NULL,
  verdict text NOT NULL CHECK (verdict IN ('passed_filter','dropped','failed')),
  sharpe double precision,
  record text NOT NULL,
  sha256 text NOT NULL
);
DROP TRIGGER IF EXISTS mantik_kalshi_history_check_runs_append_only ON mantik_kalshi_history_check_runs;
CREATE TRIGGER mantik_kalshi_history_check_runs_append_only BEFORE UPDATE OR DELETE ON mantik_kalshi_history_check_runs FOR EACH ROW EXECUTE FUNCTION mantik_kalshi_append_only();
DROP TRIGGER IF EXISTS mantik_kalshi_history_check_runs_no_truncate ON mantik_kalshi_history_check_runs;
CREATE TRIGGER mantik_kalshi_history_check_runs_no_truncate BEFORE TRUNCATE ON mantik_kalshi_history_check_runs EXECUTE FUNCTION mantik_kalshi_no_truncate();
DROP TRIGGER IF EXISTS mantik_kalshi_history_checks_append_only ON mantik_kalshi_history_checks;
CREATE TRIGGER mantik_kalshi_history_checks_append_only BEFORE UPDATE OR DELETE ON mantik_kalshi_history_checks FOR EACH ROW EXECUTE FUNCTION mantik_kalshi_append_only();
DROP TRIGGER IF EXISTS mantik_kalshi_history_checks_no_truncate ON mantik_kalshi_history_checks;
CREATE TRIGGER mantik_kalshi_history_checks_no_truncate BEFORE TRUNCATE ON mantik_kalshi_history_checks EXECUTE FUNCTION mantik_kalshi_no_truncate();
