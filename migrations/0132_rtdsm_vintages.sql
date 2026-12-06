-- Philadelphia Fed Real-Time Data Set for Macroeconomists (RTDSM) monthly
-- vintages (#199), under owner decisions 22 and 23. Each fetch keeps its exact
-- workbook body and SHA-256; each value names the response it was parsed from.
-- Rows never change.
--
-- A vintage is the whole series as published in its month. A vintage is
-- retained once: a later workbook must repeat it exactly or is refused, so a
-- read never changes. Every observation must precede its vintage month. The
-- publication rule philly-rtdsm-monthly-vintage-next-month-0930-ny-v1 is
-- applied on read, in marketdata.
CREATE TABLE IF NOT EXISTS mantik_rtdsm_responses (
    sha256 text PRIMARY KEY CHECK (sha256 ~ '^[0-9a-f]{64}$'),
    series text NOT NULL CHECK (series IN ('EMPLOY','IPT','PCPI')),
    request_url text NOT NULL CHECK (length(request_url) BETWEEN 1 AND 2048),
    received_at timestamptz NOT NULL,
    body bytea NOT NULL CHECK (octet_length(body) BETWEEN 1 AND 33554432),
    CHECK (sha256 = encode(sha256(body), 'hex')),
    UNIQUE (sha256, series)
);
CREATE TABLE IF NOT EXISTS mantik_rtdsm_values (
    series text NOT NULL CHECK (series IN ('EMPLOY','IPT','PCPI')),
    vintage date NOT NULL CHECK (extract(day FROM vintage) = 1 AND vintage >= DATE '1960-01-01'),
    observation date NOT NULL CHECK (extract(day FROM observation) = 1 AND observation >= DATE '1900-01-01'),
    value numeric NOT NULL CHECK (value > 0),
    response_sha256 text NOT NULL,
    PRIMARY KEY (series, vintage, observation),
    FOREIGN KEY (response_sha256, series) REFERENCES mantik_rtdsm_responses(sha256, series),
    CHECK (observation < vintage)
);
CREATE OR REPLACE FUNCTION mantik_rtdsm_immutable() RETURNS trigger LANGUAGE plpgsql AS $$
BEGIN
    RAISE EXCEPTION 'RTDSM custody is immutable' USING ERRCODE='23514';
END;
$$;
DROP TRIGGER IF EXISTS mantik_rtdsm_responses_immutable ON mantik_rtdsm_responses;
CREATE TRIGGER mantik_rtdsm_responses_immutable BEFORE UPDATE OR DELETE OR TRUNCATE ON mantik_rtdsm_responses
FOR EACH STATEMENT EXECUTE FUNCTION mantik_rtdsm_immutable();
DROP TRIGGER IF EXISTS mantik_rtdsm_values_immutable ON mantik_rtdsm_values;
CREATE TRIGGER mantik_rtdsm_values_immutable BEFORE UPDATE OR DELETE OR TRUNCATE ON mantik_rtdsm_values
FOR EACH STATEMENT EXECUTE FUNCTION mantik_rtdsm_immutable();
