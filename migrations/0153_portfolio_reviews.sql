CREATE TABLE IF NOT EXISTS mantik_portfolio_reviews (
    portfolio_id text NOT NULL,
    seq bigint NOT NULL CHECK (seq > 0),
    key text NOT NULL,
    at_ns bigint NOT NULL,
    expires_ns bigint,
    payload bytea NOT NULL,
    PRIMARY KEY (portfolio_id, seq),
    UNIQUE (portfolio_id, key)
);
CREATE INDEX IF NOT EXISTS mantik_portfolio_review_heads
ON mantik_portfolio_reviews(portfolio_id, seq DESC) WHERE expires_ns IS NULL;

CREATE OR REPLACE FUNCTION mantik_portfolio_reviews_immutable() RETURNS trigger LANGUAGE plpgsql AS $$
BEGIN RAISE EXCEPTION 'portfolio reviews are append-only'; END; $$;
DROP TRIGGER IF EXISTS portfolio_reviews_immutable ON mantik_portfolio_reviews;
CREATE TRIGGER portfolio_reviews_immutable BEFORE UPDATE OR DELETE OR TRUNCATE ON mantik_portfolio_reviews
FOR EACH STATEMENT EXECUTE FUNCTION mantik_portfolio_reviews_immutable();
