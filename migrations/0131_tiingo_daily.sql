-- Tiingo end-of-day rows (#160). Each fetch keeps its exact response body and
-- SHA-256; each row names the response it was parsed from. Rows never change.
--
-- Rows hold Tiingo's raw fields only: open, high, low, close, volume, divCash
-- (cash dividend on its ex-date) and splitFactor (1 when no split). Adjusted
-- fields change when later actions happen and are not kept as rows. A row is
-- single-source when no second close source covers its date: DoltHub's prices
-- start on 2011-01-03.
--
-- A row is known from its response's received_at. A changed value for the same
-- date is the next revision, and its response must be received later, so a
-- read as of an earlier clock keeps its answer. The publication rule
-- tiingo-eod-daily-2015-ny-v1 is applied on read, in marketdata.
--
-- Tiingo's terms allow internal use only: this table belongs in a private
-- database and is never exported to Git, issues or logs.
CREATE TABLE IF NOT EXISTS mantik_tiingo_daily_responses (
    sha256 text PRIMARY KEY CHECK (sha256 ~ '^[0-9a-f]{64}$'),
    ticker text NOT NULL CHECK (ticker ~ '^[A-Z][A-Z0-9.]{0,15}$'),
    request_url text NOT NULL CHECK (length(request_url) BETWEEN 1 AND 2048),
    received_at timestamptz NOT NULL,
    body bytea NOT NULL CHECK (octet_length(body) BETWEEN 1 AND 8388608),
    CHECK (sha256 = encode(sha256(body), 'hex'))
);
CREATE TABLE IF NOT EXISTS mantik_tiingo_daily_rows (
    asset_id text NOT NULL CHECK (asset_id ~ '^[A-Za-z0-9][A-Za-z0-9:._-]{0,63}$'),
    symbol text NOT NULL CHECK (symbol ~ '^[A-Z][A-Z0-9.]{0,15}$'),
    session_date date NOT NULL CHECK (session_date >= DATE '1900-01-01'),
    revision integer NOT NULL CHECK (revision >= 1),
    open numeric NOT NULL CHECK (open > 0),
    high numeric NOT NULL CHECK (high > 0),
    low numeric NOT NULL CHECK (low > 0),
    close numeric NOT NULL CHECK (close > 0),
    volume bigint NOT NULL CHECK (volume >= 0),
    div_cash numeric NOT NULL CHECK (div_cash >= 0),
    split_factor numeric NOT NULL CHECK (split_factor > 0),
    single_source boolean NOT NULL CHECK (single_source = (session_date < DATE '2011-01-03')),
    response_sha256 text NOT NULL REFERENCES mantik_tiingo_daily_responses(sha256),
    PRIMARY KEY (asset_id, session_date, revision)
);
CREATE OR REPLACE FUNCTION mantik_tiingo_daily_immutable() RETURNS trigger LANGUAGE plpgsql AS $$
BEGIN
    RAISE EXCEPTION 'Tiingo response custody is immutable' USING ERRCODE='23514';
END;
$$;
DROP TRIGGER IF EXISTS mantik_tiingo_daily_responses_immutable ON mantik_tiingo_daily_responses;
CREATE TRIGGER mantik_tiingo_daily_responses_immutable BEFORE UPDATE OR DELETE ON mantik_tiingo_daily_responses
FOR EACH ROW EXECUTE FUNCTION mantik_tiingo_daily_immutable();
CREATE OR REPLACE FUNCTION mantik_tiingo_daily_row() RETURNS trigger LANGUAGE plpgsql AS $$
BEGIN
    IF TG_OP<>'INSERT' THEN
        RAISE EXCEPTION 'Tiingo row is immutable' USING ERRCODE='23514';
    END IF;
    IF NOT EXISTS(SELECT 1 FROM mantik_tiingo_daily_responses r WHERE r.sha256=NEW.response_sha256 AND r.ticker=NEW.symbol) THEN
        RAISE EXCEPTION 'Tiingo row must name a response for its symbol' USING ERRCODE='23514';
    END IF;
    IF NEW.revision>1 AND NOT EXISTS(SELECT 1 FROM mantik_tiingo_daily_rows p
                  JOIN mantik_tiingo_daily_responses pr ON pr.sha256=p.response_sha256
                  JOIN mantik_tiingo_daily_responses nr ON nr.sha256=NEW.response_sha256
                  WHERE p.asset_id=NEW.asset_id AND p.session_date=NEW.session_date AND p.revision=NEW.revision-1
                    AND pr.received_at<nr.received_at) THEN
        RAISE EXCEPTION 'Tiingo row correction must follow its predecessor' USING ERRCODE='23514';
    END IF;
    RETURN NEW;
END;
$$;
DROP TRIGGER IF EXISTS mantik_tiingo_daily_row ON mantik_tiingo_daily_rows;
CREATE TRIGGER mantik_tiingo_daily_row BEFORE INSERT OR UPDATE OR DELETE ON mantik_tiingo_daily_rows
FOR EACH ROW EXECUTE FUNCTION mantik_tiingo_daily_row();
