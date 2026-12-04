-- Dated cash-rate observations (#157), such as FRED's DTB3 3-month T-bill
-- rate. Each fetch keeps its exact response body and SHA-256; each rate names
-- the response it was parsed from. Rows never change.
--
-- A rate is known from its response's received_at. A changed value for the
-- same date is the next revision, and its response must be received later, so
-- a read as of an earlier clock keeps its answer. Publication rules that move
-- a first revision's clock earlier are applied on read, in marketdata.
CREATE TABLE IF NOT EXISTS mantik_cash_rate_responses (
    sha256 text PRIMARY KEY CHECK (sha256 ~ '^[0-9a-f]{64}$'),
    series text NOT NULL CHECK (series ~ '^[A-Z][A-Z0-9_]{0,31}$'),
    request_url text NOT NULL CHECK (length(request_url) BETWEEN 1 AND 2048),
    received_at timestamptz NOT NULL,
    body bytea NOT NULL CHECK (octet_length(body) BETWEEN 1 AND 4194304),
    CHECK (sha256 = encode(sha256(body), 'hex'))
);
CREATE TABLE IF NOT EXISTS mantik_cash_rates (
    series text NOT NULL CHECK (series ~ '^[A-Z][A-Z0-9_]{0,31}$'),
    rate_date date NOT NULL CHECK (rate_date >= DATE '1900-01-01'),
    revision integer NOT NULL CHECK (revision >= 1),
    percent numeric NOT NULL CHECK (percent > -100 AND percent < 100),
    response_sha256 text NOT NULL REFERENCES mantik_cash_rate_responses(sha256),
    PRIMARY KEY (series, rate_date, revision)
);
CREATE OR REPLACE FUNCTION mantik_cash_rate_immutable() RETURNS trigger LANGUAGE plpgsql AS $$
BEGIN
    RAISE EXCEPTION 'cash-rate custody is immutable' USING ERRCODE='23514';
END;
$$;
DROP TRIGGER IF EXISTS mantik_cash_rate_responses_immutable ON mantik_cash_rate_responses;
CREATE TRIGGER mantik_cash_rate_responses_immutable BEFORE UPDATE OR DELETE ON mantik_cash_rate_responses
FOR EACH ROW EXECUTE FUNCTION mantik_cash_rate_immutable();
CREATE OR REPLACE FUNCTION mantik_cash_rate() RETURNS trigger LANGUAGE plpgsql AS $$
BEGIN
    IF TG_OP<>'INSERT' THEN
        RAISE EXCEPTION 'cash rate is immutable' USING ERRCODE='23514';
    END IF;
    IF NOT EXISTS(SELECT 1 FROM mantik_cash_rate_responses r WHERE r.sha256=NEW.response_sha256 AND r.series=NEW.series) THEN
        RAISE EXCEPTION 'cash rate must name a response for its series' USING ERRCODE='23514';
    END IF;
    IF NEW.revision>1 AND NOT EXISTS(SELECT 1 FROM mantik_cash_rates p
                  JOIN mantik_cash_rate_responses pr ON pr.sha256=p.response_sha256
                  JOIN mantik_cash_rate_responses nr ON nr.sha256=NEW.response_sha256
                  WHERE p.series=NEW.series AND p.rate_date=NEW.rate_date AND p.revision=NEW.revision-1
                    AND pr.received_at<nr.received_at) THEN
        RAISE EXCEPTION 'cash rate correction must follow its predecessor' USING ERRCODE='23514';
    END IF;
    RETURN NEW;
END;
$$;
DROP TRIGGER IF EXISTS mantik_cash_rate ON mantik_cash_rates;
CREATE TRIGGER mantik_cash_rate BEFORE INSERT OR UPDATE OR DELETE ON mantik_cash_rates
FOR EACH ROW EXECUTE FUNCTION mantik_cash_rate();
