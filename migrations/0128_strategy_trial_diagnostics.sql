-- Run diagnostics retained with a completed engine trial (#156). Additive:
-- earlier outcomes keep NULL, and the row stays append-only.
ALTER TABLE mantik_strategy_trial_outcomes ADD COLUMN IF NOT EXISTS diagnostics json
    CHECK (diagnostics IS NULL OR json_typeof(diagnostics)='object');
