-- Forward-trial outcomes (research loop step 5). When a trial's assessment
-- concludes, the same transaction that appends the book's qualification event
-- records the outcome here: which trial, which history check (set, number,
-- attempt), which plan, pass or fail, and why, with the whole assessment. Step
-- 6 reads failed theories from this table. A trial concludes at most once and
-- rows never change.
CREATE TABLE IF NOT EXISTS mantik_forward_trial_outcomes (
    trial_id text PRIMARY KEY REFERENCES mantik_forward_trials(id),
    plan_id text NOT NULL UNIQUE,
    book_id text NOT NULL,
    set_id text NOT NULL,
    number integer NOT NULL,
    attempt integer NOT NULL,
    strategy_id text NOT NULL,
    status text NOT NULL CHECK (status IN ('passed', 'failed', 'aborted_operational')),
    concluded_at timestamptz NOT NULL,
    payload jsonb NOT NULL CHECK (jsonb_typeof(payload) = 'object'
        AND payload->>'trial_id' = trial_id
        AND payload->>'plan_id' = plan_id
        AND payload->>'book_id' = book_id
        AND payload->>'set_id' = set_id
        AND payload->>'number' = number::text
        AND payload->>'attempt' = attempt::text
        AND payload->>'strategy_id' = strategy_id
        AND payload->>'status' = status
        AND octet_length(payload::text) <= 1048576),
    FOREIGN KEY (set_id, number, attempt) REFERENCES mantik_theory_checks(set_id, number, attempt)
);
CREATE INDEX IF NOT EXISTS mantik_forward_trial_outcomes_at ON mantik_forward_trial_outcomes (concluded_at DESC, trial_id DESC);
DROP TRIGGER IF EXISTS mantik_forward_trial_outcome_immutable ON mantik_forward_trial_outcomes;
CREATE TRIGGER mantik_forward_trial_outcome_immutable BEFORE UPDATE OR DELETE ON mantik_forward_trial_outcomes
FOR EACH ROW EXECUTE FUNCTION mantik_forward_trial_immutable();
