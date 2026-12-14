-- Weekly initial jobless claims (#419): the source fetches the claims worker
-- read, the values they carry under the publication rule
-- dol-claims-advance-thursday-0830-ny-v1, and the worker's pre-close
-- forecasts of KXJOBLESSCLAIMS markets. Results go to mantik_kalshi_results.
CREATE TABLE IF NOT EXISTS mantik_kalshi_claims_fetches (
 sha256 text PRIMARY KEY CHECK (sha256 ~ '^[0-9a-f]{64}$'),
 source text NOT NULL CHECK (source IN ('kalshi_settled','dol_r539cy')),
 url text NOT NULL,
 observed_at timestamptz NOT NULL,
 recorded_at timestamptz NOT NULL DEFAULT clock_timestamp(),
 CHECK (observed_at <= recorded_at)
);
CREATE INDEX IF NOT EXISTS mantik_kalshi_claims_fetches_source ON mantik_kalshi_claims_fetches(source, observed_at);
-- kind 'advance' is the first published seasonally adjusted figure, one per
-- week; kind 'dol_revised' is DOL's current figure, one row each time a fetch
-- shows a value that differs from the latest stored one, so a revision adds a
-- row and never replaces one.
CREATE TABLE IF NOT EXISTS mantik_kalshi_claims_values (
 kind text NOT NULL CHECK (kind IN ('advance','dol_revised')),
 week_ending date NOT NULL CHECK (extract(isodow FROM week_ending) = 6),
 value bigint NOT NULL CHECK (value > 0),
 released_at timestamptz NOT NULL,
 observed_at timestamptz NOT NULL,
 source_sha256 text NOT NULL REFERENCES mantik_kalshi_claims_fetches(sha256),
 recorded_at timestamptz NOT NULL DEFAULT clock_timestamp(),
 PRIMARY KEY (kind, week_ending, source_sha256),
 CHECK (released_at <= observed_at AND observed_at <= recorded_at)
);
CREATE UNIQUE INDEX IF NOT EXISTS mantik_kalshi_claims_one_advance ON mantik_kalshi_claims_values(week_ending) WHERE kind = 'advance';
CREATE TABLE IF NOT EXISTS mantik_kalshi_claims_predictions (
 id text PRIMARY KEY,
 market_ticker text NOT NULL,
 model_version text NOT NULL,
 as_of timestamptz NOT NULL,
 close_time timestamptz NOT NULL,
 recorded_at timestamptz NOT NULL DEFAULT clock_timestamp(),
 probability double precision NOT NULL CHECK (probability >= 0 AND probability <= 1),
 payload bytea NOT NULL,
 CHECK (as_of <= recorded_at AND recorded_at < close_time)
);
CREATE INDEX IF NOT EXISTS mantik_kalshi_claims_predictions_market ON mantik_kalshi_claims_predictions(market_ticker, recorded_at);
CREATE OR REPLACE FUNCTION mantik_kalshi_claims_admit() RETURNS trigger LANGUAGE plpgsql AS $$
BEGIN
 NEW.recorded_at := clock_timestamp();
 IF NEW.as_of > NEW.recorded_at OR NEW.recorded_at >= NEW.close_time THEN
  RAISE EXCEPTION 'Claims predictions require available inputs and pre-close storage';
 END IF;
 RETURN NEW;
END; $$;
DROP TRIGGER IF EXISTS mantik_kalshi_claims_admit ON mantik_kalshi_claims_predictions;
CREATE TRIGGER mantik_kalshi_claims_admit BEFORE INSERT ON mantik_kalshi_claims_predictions FOR EACH ROW EXECUTE FUNCTION mantik_kalshi_claims_admit();
DROP TRIGGER IF EXISTS mantik_kalshi_claims_fetches_append_only ON mantik_kalshi_claims_fetches;
CREATE TRIGGER mantik_kalshi_claims_fetches_append_only BEFORE UPDATE OR DELETE ON mantik_kalshi_claims_fetches FOR EACH ROW EXECUTE FUNCTION mantik_kalshi_append_only();
DROP TRIGGER IF EXISTS mantik_kalshi_claims_fetches_no_truncate ON mantik_kalshi_claims_fetches;
CREATE TRIGGER mantik_kalshi_claims_fetches_no_truncate BEFORE TRUNCATE ON mantik_kalshi_claims_fetches FOR EACH STATEMENT EXECUTE FUNCTION mantik_kalshi_no_truncate();
DROP TRIGGER IF EXISTS mantik_kalshi_claims_values_append_only ON mantik_kalshi_claims_values;
CREATE TRIGGER mantik_kalshi_claims_values_append_only BEFORE UPDATE OR DELETE ON mantik_kalshi_claims_values FOR EACH ROW EXECUTE FUNCTION mantik_kalshi_append_only();
DROP TRIGGER IF EXISTS mantik_kalshi_claims_values_no_truncate ON mantik_kalshi_claims_values;
CREATE TRIGGER mantik_kalshi_claims_values_no_truncate BEFORE TRUNCATE ON mantik_kalshi_claims_values FOR EACH STATEMENT EXECUTE FUNCTION mantik_kalshi_no_truncate();
DROP TRIGGER IF EXISTS mantik_kalshi_claims_predictions_append_only ON mantik_kalshi_claims_predictions;
CREATE TRIGGER mantik_kalshi_claims_predictions_append_only BEFORE UPDATE OR DELETE ON mantik_kalshi_claims_predictions FOR EACH ROW EXECUTE FUNCTION mantik_kalshi_append_only();
DROP TRIGGER IF EXISTS mantik_kalshi_claims_predictions_no_truncate ON mantik_kalshi_claims_predictions;
CREATE TRIGGER mantik_kalshi_claims_predictions_no_truncate BEFORE TRUNCATE ON mantik_kalshi_claims_predictions FOR EACH STATEMENT EXECUTE FUNCTION mantik_kalshi_no_truncate();
