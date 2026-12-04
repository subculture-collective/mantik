-- Additive: completed strategy trials may retain run diagnostics beside their
-- outcome. Older outcomes keep a NULL value and unchanged meaning.
ALTER TABLE mantik_strategy_trial_outcomes ADD COLUMN IF NOT EXISTS diagnostics json
    CHECK (diagnostics IS NULL OR (json_typeof(diagnostics)='object' AND status='completed' AND octet_length(diagnostics::text)<=4096));
