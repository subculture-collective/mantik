-- One market scan per trading session (research loop step 1). A scan ranks
-- the liquid US stocks by the session's move, volume against the usual
-- volume, opening gap and new 52-week highs and lows, and its picks feed the
-- research queue. It holds no strategy, order, size or allocation.
--
-- payload is the whole scan as marketscan.Scan JSON. Rows never change, so a
-- session's scan is the one first recorded for it.
CREATE TABLE IF NOT EXISTS mantik_market_scans (
    session_date date PRIMARY KEY CHECK (session_date >= DATE '1993-01-01'),
    observed_at timestamptz NOT NULL,
    payload jsonb NOT NULL CHECK (jsonb_typeof(payload) = 'object'
        AND payload->>'session_date' = to_char(session_date, 'YYYY-MM-DD')
        AND octet_length(payload::text) <= 4194304)
);
CREATE OR REPLACE FUNCTION mantik_market_scan_immutable() RETURNS trigger LANGUAGE plpgsql AS $$
BEGIN
    RAISE EXCEPTION 'market scan is immutable' USING ERRCODE='23514';
END;
$$;
DROP TRIGGER IF EXISTS mantik_market_scan_immutable ON mantik_market_scans;
CREATE TRIGGER mantik_market_scan_immutable BEFORE UPDATE OR DELETE ON mantik_market_scans
FOR EACH ROW EXECUTE FUNCTION mantik_market_scan_immutable();
