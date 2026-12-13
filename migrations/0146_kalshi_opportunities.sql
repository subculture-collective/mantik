CREATE TABLE IF NOT EXISTS mantik_kalshi_opportunities (
  id text PRIMARY KEY CHECK (id ~ '^[0-9a-f]{64}$'),
  recipe_identity text NOT NULL CHECK (recipe_identity ~ '^[0-9a-f]{64}$'),
  recipe_label text NOT NULL,
  event_ticker text NOT NULL,
  side text NOT NULL CHECK (side IN ('yes','no')),
  markets integer NOT NULL CHECK (markets >= 2),
  as_of timestamptz NOT NULL,
  sets bigint NOT NULL CHECK (sets >= 1),
  taken_sets bigint NOT NULL CHECK (taken_sets >= 0),
  cost_micros bigint NOT NULL CHECK (cost_micros > 0),
  fee_micros bigint NOT NULL CHECK (fee_micros >= 0),
  payout_micros bigint NOT NULL,
  edge_micros bigint NOT NULL CHECK (edge_micros = payout_micros - cost_micros AND edge_micros > 0),
  margin_micros bigint NOT NULL CHECK (margin_micros > 0),
  reason text NOT NULL CHECK ((reason = 'taken') = (taken_sets > 0)),
  legs text NOT NULL
);
CREATE INDEX IF NOT EXISTS mantik_kalshi_opportunities_newest ON mantik_kalshi_opportunities(as_of DESC, id);
DROP TRIGGER IF EXISTS mantik_kalshi_opportunities_append_only ON mantik_kalshi_opportunities;
CREATE TRIGGER mantik_kalshi_opportunities_append_only BEFORE UPDATE OR DELETE ON mantik_kalshi_opportunities FOR EACH ROW EXECUTE FUNCTION mantik_kalshi_append_only();
DROP TRIGGER IF EXISTS mantik_kalshi_opportunities_no_truncate ON mantik_kalshi_opportunities;
CREATE TRIGGER mantik_kalshi_opportunities_no_truncate BEFORE TRUNCATE ON mantik_kalshi_opportunities EXECUTE FUNCTION mantik_kalshi_no_truncate();
