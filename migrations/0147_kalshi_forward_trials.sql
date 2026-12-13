-- Kalshi forward trials (#410). A Kalshi recipe version is admitted to a
-- forward trial as a trial sleeve in a Kalshi paper book. Each row is the
-- trial's declaration (recipe identity, markets in scope, budget, window and
-- minimum events), written before its sleeve opens. A recipe identity gets
-- one trial. A history check, when named, must be a passed check of the same
-- recipe. These trials count in the forward programme's K with the stock
-- trials. Rows never change.
CREATE TABLE IF NOT EXISTS mantik_kalshi_forward_trials (
    id text PRIMARY KEY CHECK (id ~ '^kft-[0-9a-f]{16}$'),
    book_id text NOT NULL REFERENCES mantik_kalshi_books(id),
    sleeve_id text NOT NULL CHECK (sleeve_id ~ '^trial-[0-9a-f]{16}$'),
    recipe_identity text NOT NULL UNIQUE CHECK (recipe_identity ~ '^[0-9a-f]{64}$'),
    history_check_id text REFERENCES mantik_kalshi_history_checks(id),
    declared_at timestamptz NOT NULL,
    payload jsonb NOT NULL CHECK (jsonb_typeof(payload) = 'object'
        AND payload->>'id' = id
        AND payload->>'venue' = 'kalshi'
        AND payload->>'book_id' = book_id
        AND payload->>'sleeve_id' = sleeve_id
        AND payload->>'recipe_identity' = recipe_identity
        AND payload->>'history_check_id' IS NOT DISTINCT FROM history_check_id
        AND octet_length(payload::text) <= 65536),
    UNIQUE (book_id, sleeve_id),
    CHECK (substr(id, 5) = substr(recipe_identity, 1, 16) AND substr(sleeve_id, 7) = substr(recipe_identity, 1, 16))
);
CREATE INDEX IF NOT EXISTS mantik_kalshi_forward_trials_declared ON mantik_kalshi_forward_trials (declared_at, id);
DROP TRIGGER IF EXISTS mantik_kalshi_forward_trials_append_only ON mantik_kalshi_forward_trials;
CREATE TRIGGER mantik_kalshi_forward_trials_append_only BEFORE UPDATE OR DELETE ON mantik_kalshi_forward_trials FOR EACH ROW EXECUTE FUNCTION mantik_kalshi_append_only();
DROP TRIGGER IF EXISTS mantik_kalshi_forward_trials_no_truncate ON mantik_kalshi_forward_trials;
CREATE TRIGGER mantik_kalshi_forward_trials_no_truncate BEFORE TRUNCATE ON mantik_kalshi_forward_trials EXECUTE FUNCTION mantik_kalshi_no_truncate();
