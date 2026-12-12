-- The quick history check of each kept theory (research loop step 3). A check
-- runs the theory through the engine on stored daily bars and records the
-- runs, the scores and the outcome: lead, dropped or failed. It is a filter,
-- not evidence; it holds no order, size or allocation.
--
-- A check that fails is tried again as the next attempt, at most three in
-- all. Rows never change.
CREATE TABLE IF NOT EXISTS mantik_theory_checks (
    set_id text NOT NULL REFERENCES mantik_theory_sets(id),
    number integer NOT NULL CHECK (number BETWEEN 1 AND 6),
    attempt integer NOT NULL CHECK (attempt BETWEEN 1 AND 3),
    status text NOT NULL CHECK (status IN ('lead', 'dropped', 'failed')),
    checked_at timestamptz NOT NULL,
    payload jsonb NOT NULL CHECK (jsonb_typeof(payload) = 'object'
        AND payload->>'set_id' = set_id
        AND payload->>'number' = number::text
        AND payload->>'attempt' = attempt::text
        AND payload->>'status' = status
        AND octet_length(payload::text) <= 524288),
    PRIMARY KEY (set_id, number, attempt)
);
CREATE INDEX IF NOT EXISTS mantik_theory_checks_checked ON mantik_theory_checks (checked_at DESC, set_id DESC, number DESC, attempt DESC);
CREATE OR REPLACE FUNCTION mantik_theory_check_immutable() RETURNS trigger LANGUAGE plpgsql AS $$
BEGIN
    RAISE EXCEPTION 'theory check is immutable' USING ERRCODE='23514';
END;
$$;
DROP TRIGGER IF EXISTS mantik_theory_check_immutable ON mantik_theory_checks;
CREATE TRIGGER mantik_theory_check_immutable BEFORE UPDATE OR DELETE ON mantik_theory_checks
FOR EACH ROW EXECUTE FUNCTION mantik_theory_check_immutable();
