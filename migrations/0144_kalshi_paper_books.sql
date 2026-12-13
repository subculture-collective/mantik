-- Kalshi paper books (#398). A book is Mantik's own paper trading on Kalshi:
-- a paper balance split into labelled sleeves, each replayed through the
-- in-memory NotionalBook from an append-only command log. Rows never change:
-- a pause is a command, and a writer appends at the version it read.
CREATE TABLE IF NOT EXISTS mantik_kalshi_books (
    id text PRIMARY KEY CHECK (id ~ '^[A-Za-z0-9][A-Za-z0-9_.-]{0,127}$'),
    initial_micros bigint NOT NULL CHECK (initial_micros > 0 AND initial_micros <= 1000000000000),
    created_at timestamptz NOT NULL
);
CREATE TABLE IF NOT EXISTS mantik_kalshi_book_sleeves (
    book_id text NOT NULL REFERENCES mantik_kalshi_books(id),
    sleeve_id text NOT NULL CHECK (sleeve_id ~ '^[A-Za-z0-9][A-Za-z0-9_.-]{0,127}$'),
    label text NOT NULL CHECK (label IN ('rehearsal', 'trial', 'promoted')),
    capital_micros bigint NOT NULL CHECK (capital_micros > 0 AND capital_micros <= 1000000000000),
    opened_seq bigint NOT NULL CHECK (opened_seq > 0),
    PRIMARY KEY (book_id, sleeve_id),
    UNIQUE (book_id, opened_seq)
);
CREATE TABLE IF NOT EXISTS mantik_kalshi_book_commands (
    book_id text NOT NULL REFERENCES mantik_kalshi_books(id),
    seq bigint NOT NULL CHECK (seq > 0),
    kind text NOT NULL CHECK (kind IN ('open', 'order', 'cancel', 'fill', 'expiry', 'settlement', 'pause', 'resume')),
    sleeve_id text,
    at timestamptz NOT NULL,
    evidence text[] NOT NULL CHECK (array_to_string(evidence, ',') ~ '^([0-9a-f]{64}(,[0-9a-f]{64})*)?$'
        AND (kind NOT IN ('order', 'fill', 'settlement') OR cardinality(evidence) > 0)),
    payload jsonb NOT NULL CHECK (jsonb_typeof(payload) = 'object' AND octet_length(payload::text) <= 1048576),
    recorded_at timestamptz NOT NULL DEFAULT now(),
    PRIMARY KEY (book_id, seq),
    CHECK ((kind IN ('pause', 'resume')) = (sleeve_id IS NULL)),
    FOREIGN KEY (book_id, sleeve_id) REFERENCES mantik_kalshi_book_sleeves(book_id, sleeve_id)
);
CREATE OR REPLACE FUNCTION mantik_kalshi_book_append_only() RETURNS trigger LANGUAGE plpgsql AS $$
BEGIN RAISE EXCEPTION 'Kalshi paper book records are append-only'; END; $$;
DROP TRIGGER IF EXISTS mantik_kalshi_books_append_only ON mantik_kalshi_books;
CREATE TRIGGER mantik_kalshi_books_append_only BEFORE UPDATE OR DELETE ON mantik_kalshi_books FOR EACH ROW EXECUTE FUNCTION mantik_kalshi_book_append_only();
DROP TRIGGER IF EXISTS mantik_kalshi_book_sleeves_append_only ON mantik_kalshi_book_sleeves;
CREATE TRIGGER mantik_kalshi_book_sleeves_append_only BEFORE UPDATE OR DELETE ON mantik_kalshi_book_sleeves FOR EACH ROW EXECUTE FUNCTION mantik_kalshi_book_append_only();
DROP TRIGGER IF EXISTS mantik_kalshi_book_commands_append_only ON mantik_kalshi_book_commands;
CREATE TRIGGER mantik_kalshi_book_commands_append_only BEFORE UPDATE OR DELETE ON mantik_kalshi_book_commands FOR EACH ROW EXECUTE FUNCTION mantik_kalshi_book_append_only();
DROP TRIGGER IF EXISTS mantik_kalshi_books_no_truncate ON mantik_kalshi_books;
CREATE TRIGGER mantik_kalshi_books_no_truncate BEFORE TRUNCATE ON mantik_kalshi_books EXECUTE FUNCTION mantik_kalshi_book_append_only();
DROP TRIGGER IF EXISTS mantik_kalshi_book_sleeves_no_truncate ON mantik_kalshi_book_sleeves;
CREATE TRIGGER mantik_kalshi_book_sleeves_no_truncate BEFORE TRUNCATE ON mantik_kalshi_book_sleeves EXECUTE FUNCTION mantik_kalshi_book_append_only();
DROP TRIGGER IF EXISTS mantik_kalshi_book_commands_no_truncate ON mantik_kalshi_book_commands;
CREATE TRIGGER mantik_kalshi_book_commands_no_truncate BEFORE TRUNCATE ON mantik_kalshi_book_commands EXECUTE FUNCTION mantik_kalshi_book_append_only();
