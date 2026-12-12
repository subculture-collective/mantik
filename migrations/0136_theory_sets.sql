-- The theories one investigation proposed (research loop step 2). A set holds
-- the note's evidence, the model that proposed the theories, and each theory:
-- a typed strategy spec, the stocks it trades and the reason for it, kept or
-- dropped with the reason. It holds no order, size or allocation.
--
-- id is the note's time and stock. Rows never change, so sending a note again
-- stores nothing new.
CREATE TABLE IF NOT EXISTS mantik_theory_sets (
    id text PRIMARY KEY CHECK (id ~ '^[0-9]{8}T[0-9]{6}Z-[A-Z][A-Z0-9.]{0,15}$'),
    symbol text NOT NULL CHECK (symbol ~ '^[A-Z][A-Z0-9.]{0,15}$'),
    note_at timestamptz NOT NULL,
    recorded_at timestamptz NOT NULL,
    payload jsonb NOT NULL CHECK (jsonb_typeof(payload) = 'object'
        AND payload->>'id' = id
        AND payload->>'symbol' = symbol
        AND octet_length(payload::text) <= 524288)
);
CREATE INDEX IF NOT EXISTS mantik_theory_sets_note ON mantik_theory_sets (note_at DESC, id DESC);
CREATE OR REPLACE FUNCTION mantik_theory_set_immutable() RETURNS trigger LANGUAGE plpgsql AS $$
BEGIN
    RAISE EXCEPTION 'theory set is immutable' USING ERRCODE='23514';
END;
$$;
DROP TRIGGER IF EXISTS mantik_theory_set_immutable ON mantik_theory_sets;
CREATE TRIGGER mantik_theory_set_immutable BEFORE UPDATE OR DELETE ON mantik_theory_sets
FOR EACH ROW EXECUTE FUNCTION mantik_theory_set_immutable();
