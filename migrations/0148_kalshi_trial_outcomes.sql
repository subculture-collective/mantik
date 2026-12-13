-- Kalshi trial assessment and promotion (#413). A Kalshi trial concludes at
-- most once, after its outcome deadline, under prospective-kalshi-event-v1:
-- passed, failed or aborted_operational, with the whole assessment. A pass
-- promotes the recipe to a promoted sleeve in the same paper book; the
-- overseer reviews each promoted sleeve once a New York day. The cycle marks
-- each New York date on which it saved the book, so an assessment can tell
-- missed cycles from a recipe's own result. Rows never change.
CREATE TABLE IF NOT EXISTS mantik_kalshi_forward_trial_outcomes (
    trial_id text PRIMARY KEY REFERENCES mantik_kalshi_forward_trials(id),
    book_id text NOT NULL REFERENCES mantik_kalshi_books(id),
    sleeve_id text NOT NULL,
    status text NOT NULL CHECK (status IN ('passed', 'failed', 'aborted_operational')),
    concluded_at timestamptz NOT NULL,
    payload jsonb NOT NULL CHECK (jsonb_typeof(payload) = 'object'
        AND payload->>'trial_id' = trial_id
        AND payload->>'book_id' = book_id
        AND payload->>'sleeve_id' = sleeve_id
        AND payload->>'status' = status
        AND octet_length(payload::text) <= 4194304)
);
CREATE INDEX IF NOT EXISTS mantik_kalshi_forward_trial_outcomes_at ON mantik_kalshi_forward_trial_outcomes (concluded_at DESC, trial_id DESC);
DROP TRIGGER IF EXISTS mantik_kalshi_forward_trial_outcomes_append_only ON mantik_kalshi_forward_trial_outcomes;
CREATE TRIGGER mantik_kalshi_forward_trial_outcomes_append_only BEFORE UPDATE OR DELETE ON mantik_kalshi_forward_trial_outcomes FOR EACH ROW EXECUTE FUNCTION mantik_kalshi_append_only();
DROP TRIGGER IF EXISTS mantik_kalshi_forward_trial_outcomes_no_truncate ON mantik_kalshi_forward_trial_outcomes;
CREATE TRIGGER mantik_kalshi_forward_trial_outcomes_no_truncate BEFORE TRUNCATE ON mantik_kalshi_forward_trial_outcomes EXECUTE FUNCTION mantik_kalshi_no_truncate();

CREATE TABLE IF NOT EXISTS mantik_kalshi_sleeve_reviews (
    id text PRIMARY KEY,
    book_id text NOT NULL REFERENCES mantik_kalshi_books(id),
    sleeve_id text NOT NULL,
    day date NOT NULL,
    action text NOT NULL CHECK (action IN ('hold', 'cut', 'demote', 'retire')),
    reviewed_at timestamptz NOT NULL,
    payload jsonb NOT NULL CHECK (jsonb_typeof(payload) = 'object'
        AND payload->>'id' = id
        AND payload->>'book_id' = book_id
        AND payload->>'sleeve_id' = sleeve_id
        AND payload->>'day' = day::text
        AND payload->>'action' = action
        AND octet_length(payload::text) <= 65536),
    UNIQUE (book_id, sleeve_id, day)
);
DROP TRIGGER IF EXISTS mantik_kalshi_sleeve_reviews_append_only ON mantik_kalshi_sleeve_reviews;
CREATE TRIGGER mantik_kalshi_sleeve_reviews_append_only BEFORE UPDATE OR DELETE ON mantik_kalshi_sleeve_reviews FOR EACH ROW EXECUTE FUNCTION mantik_kalshi_append_only();
DROP TRIGGER IF EXISTS mantik_kalshi_sleeve_reviews_no_truncate ON mantik_kalshi_sleeve_reviews;
CREATE TRIGGER mantik_kalshi_sleeve_reviews_no_truncate BEFORE TRUNCATE ON mantik_kalshi_sleeve_reviews EXECUTE FUNCTION mantik_kalshi_no_truncate();

CREATE TABLE IF NOT EXISTS mantik_kalshi_cycle_days (
    book_id text NOT NULL REFERENCES mantik_kalshi_books(id),
    day date NOT NULL,
    first_at timestamptz NOT NULL,
    PRIMARY KEY (book_id, day)
);
DROP TRIGGER IF EXISTS mantik_kalshi_cycle_days_append_only ON mantik_kalshi_cycle_days;
CREATE TRIGGER mantik_kalshi_cycle_days_append_only BEFORE UPDATE OR DELETE ON mantik_kalshi_cycle_days FOR EACH ROW EXECUTE FUNCTION mantik_kalshi_append_only();
DROP TRIGGER IF EXISTS mantik_kalshi_cycle_days_no_truncate ON mantik_kalshi_cycle_days;
CREATE TRIGGER mantik_kalshi_cycle_days_no_truncate BEFORE TRUNCATE ON mantik_kalshi_cycle_days EXECUTE FUNCTION mantik_kalshi_no_truncate();
