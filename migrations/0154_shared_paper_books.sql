-- One main portfolio may use a bounded logical cash slice on an existing
-- Alpaca paper account. The immutable JSON config identifies its parent.
ALTER TABLE mantik_capped_books DROP CONSTRAINT IF EXISTS mantik_capped_books_broker_account_key;
CREATE UNIQUE INDEX IF NOT EXISTS mantik_capped_books_unshared_broker_account
 ON mantik_capped_books(broker_account)
 WHERE coalesce(config->>'SharedParent','')='';
CREATE UNIQUE INDEX IF NOT EXISTS mantik_capped_books_shared_parent
 ON mantik_capped_books((config->>'SharedParent'))
 WHERE coalesce(config->>'SharedParent','')<>'';
