-- Synthetic psql smoke test. Temporary tables shadow every source.
CREATE TEMP TABLE mantik_state(id text,payload jsonb);
INSERT INTO mantik_state VALUES ('demo','{"routing":{"sec_market_dispatches":[{"id":"active"}]}}');
CREATE TEMP TABLE mantik_social_archive(kind text,sequence bigint,payload bytea);
INSERT INTO mantik_social_archive VALUES ('sec_case',1,'{"dispatch":{"id":"archived"}}');
CREATE TEMP TABLE mantik_social_watch_journal(singleton boolean,payload bytea);
INSERT INTO mantik_social_watch_journal VALUES (true,'{"schema":"synthetic"}');
CREATE TEMP TABLE mantik_capped_books(id text,config json);
CREATE TEMP TABLE mantik_capped_book_heads(book_id text,state json);
CREATE TEMP TABLE mantik_capped_book_events(book_id text,sequence bigint,payload json);
INSERT INTO mantik_capped_books VALUES ('b','{}'),('a','{}');
INSERT INTO mantik_capped_book_heads VALUES ('b','{"Version":42}');
INSERT INTO mantik_capped_book_events VALUES ('a',2,'{"ID":"b"}'),('a',1,'{"ID":"a"}');
CREATE TEMP TABLE mantik_forward_trials(id text,payload jsonb);
CREATE TEMP TABLE mantik_kalshi_forward_trials(id text,payload jsonb);
CREATE TEMP TABLE mantik_forward_trial_outcomes(trial_id text,payload jsonb);
INSERT INTO mantik_forward_trials VALUES ('b','{"id":"b"}'),('a','{"id":"a"}');
\ir natural.sql
