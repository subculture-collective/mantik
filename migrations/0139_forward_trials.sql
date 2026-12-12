-- Forward trials (research loop step 4). Each weekday an admission run ranks
-- the history check's leads and admits the best into forward paper trials on
-- a trial book, within 8 running trials and the safety worker's 64 symbols.
-- A run records every admission and every new or changed skip with its
-- reason. A trial is admitted at most once per lead and per strategy, and only
-- from a recorded lead. Rows never change.
CREATE TABLE IF NOT EXISTS mantik_forward_trial_runs (
    id text PRIMARY KEY,
    book_id text NOT NULL,
    run_at timestamptz NOT NULL,
    payload jsonb NOT NULL CHECK (jsonb_typeof(payload) = 'object'
        AND payload->>'id' = id
        AND payload->>'book_id' = book_id
        AND jsonb_typeof(payload->'decisions') = 'array'
        AND octet_length(payload::text) <= 2097152)
);
CREATE INDEX IF NOT EXISTS mantik_forward_trial_runs_at ON mantik_forward_trial_runs (run_at DESC, id DESC);
CREATE TABLE IF NOT EXISTS mantik_forward_trials (
    id text PRIMARY KEY,
    run_id text NOT NULL REFERENCES mantik_forward_trial_runs(id),
    book_id text NOT NULL,
    set_id text NOT NULL,
    number integer NOT NULL,
    attempt integer NOT NULL,
    strategy_id text NOT NULL UNIQUE,
    admitted_at timestamptz NOT NULL,
    payload jsonb NOT NULL CHECK (jsonb_typeof(payload) = 'object'
        AND payload->>'id' = id
        AND payload->>'run_id' = run_id
        AND payload->>'book_id' = book_id
        AND payload->>'set_id' = set_id
        AND payload->>'number' = number::text
        AND payload->>'attempt' = attempt::text
        AND payload->>'strategy_id' = strategy_id
        AND octet_length(payload::text) <= 65536),
    UNIQUE (set_id, number),
    FOREIGN KEY (set_id, number, attempt) REFERENCES mantik_theory_checks(set_id, number, attempt)
);
CREATE INDEX IF NOT EXISTS mantik_forward_trials_admitted ON mantik_forward_trials (admitted_at DESC, id DESC);
CREATE OR REPLACE FUNCTION mantik_forward_trial_immutable() RETURNS trigger LANGUAGE plpgsql AS $$
BEGIN
    RAISE EXCEPTION 'forward trial records are immutable' USING ERRCODE='23514';
END;
$$;
DROP TRIGGER IF EXISTS mantik_forward_trial_run_immutable ON mantik_forward_trial_runs;
CREATE TRIGGER mantik_forward_trial_run_immutable BEFORE UPDATE OR DELETE ON mantik_forward_trial_runs
FOR EACH ROW EXECUTE FUNCTION mantik_forward_trial_immutable();
DROP TRIGGER IF EXISTS mantik_forward_trial_immutable ON mantik_forward_trials;
CREATE TRIGGER mantik_forward_trial_immutable BEFORE UPDATE OR DELETE ON mantik_forward_trials
FOR EACH ROW EXECUTE FUNCTION mantik_forward_trial_immutable();
