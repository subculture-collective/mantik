-- One run per registered research-programme hypothesis (#163). A run is
-- claimed after its gate inputs pass the computed source review and before
-- the gate is declared, so a hypothesis spends its slot in the programme's
-- budget at most once. The claim records which registry version and entry
-- digest it ran; the outcome is written once and never changes.
CREATE TABLE IF NOT EXISTS mantik_programme_runs (
    programme text NOT NULL CHECK (programme ~ '^[a-z0-9][a-z0-9-]{0,63}$'),
    hypothesis text NOT NULL CHECK (hypothesis ~ '^[a-z0-9][a-z0-9-]{0,63}$'),
    registry_version integer NOT NULL CHECK (registry_version >= 1),
    entry_sha256 text NOT NULL CHECK (entry_sha256 ~ '^[0-9a-f]{64}$'),
    run_window text NOT NULL CHECK (run_window ~ '^[a-z0-9][a-z0-9-]{0,63}$'),
    gate_id text NOT NULL CHECK (length(gate_id) BETWEEN 1 AND 128),
    claimed_at timestamptz NOT NULL,
    outcome_status text CHECK (outcome_status IS NULL OR outcome_status ~ '^[a-z_]{1,64}$'),
    outcome_error text CHECK (outcome_error IS NULL OR length(outcome_error) <= 4096),
    finished_at timestamptz,
    PRIMARY KEY (programme, hypothesis),
    UNIQUE (gate_id),
    CHECK ((outcome_status IS NULL) = (finished_at IS NULL)),
    CHECK (outcome_error IS NULL OR outcome_status IS NOT NULL),
    CHECK (finished_at IS NULL OR finished_at >= claimed_at)
);
CREATE OR REPLACE FUNCTION mantik_programme_run() RETURNS trigger LANGUAGE plpgsql AS $$
BEGIN
    IF TG_OP='DELETE' THEN
        RAISE EXCEPTION 'programme runs are never deleted' USING ERRCODE='23514';
    END IF;
    IF TG_OP='UPDATE' AND (OLD.outcome_status IS NOT NULL
        OR (NEW.programme, NEW.hypothesis, NEW.registry_version, NEW.entry_sha256, NEW.run_window, NEW.gate_id, NEW.claimed_at)
           IS DISTINCT FROM (OLD.programme, OLD.hypothesis, OLD.registry_version, OLD.entry_sha256, OLD.run_window, OLD.gate_id, OLD.claimed_at)) THEN
        RAISE EXCEPTION 'a programme run records its outcome once' USING ERRCODE='23514';
    END IF;
    RETURN NEW;
END;
$$;
DROP TRIGGER IF EXISTS mantik_programme_run ON mantik_programme_runs;
CREATE TRIGGER mantik_programme_run BEFORE UPDATE OR DELETE ON mantik_programme_runs
FOR EACH ROW EXECUTE FUNCTION mantik_programme_run();
