-- One immutable chain per opportunity. Sequence zero freezes the binding.
CREATE TABLE IF NOT EXISTS mantik_position_reviews (
    position_id text NOT NULL CHECK (position_id <> ''),
    seq bigint NOT NULL CHECK (seq >= 0),
    binding json,
    review json NOT NULL CHECK (json_typeof(review) = 'object'),
    PRIMARY KEY (position_id, seq),
    CHECK ((seq = 0) = (binding IS NOT NULL)),
    CHECK (binding IS NULL OR binding #>> '{Decision,Proposal,Opportunity,ID}' = position_id)
);
CREATE OR REPLACE FUNCTION mantik_position_review_immutable() RETURNS trigger LANGUAGE plpgsql AS $$
BEGIN RAISE EXCEPTION 'paper position reviews are append-only'; END; $$;
DROP TRIGGER IF EXISTS position_review_immutable ON mantik_position_reviews;
CREATE TRIGGER position_review_immutable BEFORE UPDATE OR DELETE OR TRUNCATE ON mantik_position_reviews
FOR EACH STATEMENT EXECUTE FUNCTION mantik_position_review_immutable();
