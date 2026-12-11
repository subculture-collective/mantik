-- Social journal archive (#301). Rotation moves every journal entry up to the
-- head here, and finished research dispatches with their routing records. Each
-- kind is one hash chain numbered from 1; the working journal pins both heads.
-- keys name what a row can be found by: a command, a post, a request or
-- copy-follow record, an entry hash or a routing case. Rows never change.
CREATE TABLE IF NOT EXISTS mantik_social_archive (
    kind text NOT NULL CHECK (kind IN ('entry','dispatch')),
    sequence bigint NOT NULL CHECK (sequence > 0),
    sha256 text NOT NULL CHECK (sha256 ~ '^[a-f0-9]{64}$'),
    keys text[] NOT NULL CHECK (cardinality(keys) BETWEEN 1 AND 64),
    payload bytea NOT NULL CHECK (octet_length(payload) BETWEEN 2 AND 4194304),
    PRIMARY KEY (kind, sequence)
);
CREATE INDEX IF NOT EXISTS mantik_social_archive_keys ON mantik_social_archive USING gin (keys);
CREATE OR REPLACE FUNCTION mantik_social_archive_immutable() RETURNS trigger LANGUAGE plpgsql AS $$
BEGIN
    RAISE EXCEPTION 'social archive is append-only' USING ERRCODE='23514';
END;
$$;
DROP TRIGGER IF EXISTS mantik_social_archive_immutable ON mantik_social_archive;
CREATE TRIGGER mantik_social_archive_immutable BEFORE UPDATE OR DELETE OR TRUNCATE ON mantik_social_archive
FOR EACH STATEMENT EXECUTE FUNCTION mantik_social_archive_immutable();
-- Older binaries refuse schema 134 when they start; this comment records why.
COMMENT ON TABLE mantik_social_watch_journal IS 'schema134: working journal after rotation; archived entries and finished dispatches in mantik_social_archive';
