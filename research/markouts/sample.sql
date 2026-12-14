-- psql -XqAt. Only public market fields. Never export originals or account data.
BEGIN TRANSACTION ISOLATION LEVEL REPEATABLE READ READ ONLY;
SELECT json_build_array('trade',market_ticker,created_at,trade_id,taker_side,yes_price,count)
FROM mantik_kalshi_trades WHERE observed_at <= :'cutoff' AND created_at <= :'entries_through' AND created_at <= :'cutoff' AND created_at >= :'start';
SELECT json_build_array('book',market_ticker,observed_at,payload->'Book')
FROM mantik_kalshi_order_books WHERE observed_at <= :'cutoff' AND observed_at >= :'start'::timestamptz - interval '15 minutes';
SELECT json_build_array('market',ticker,observed_at,payload->>'EventTicker',
 (payload->>'SeriesOriginal')::jsonb#>>'{series,fee_type}',
 (payload->>'SeriesOriginal')::jsonb#>>'{series,fee_multiplier}',payload->>'CloseTime')
FROM mantik_kalshi_markets WHERE observed_at <= :'cutoff';
SELECT json_build_array('event',event_ticker,observed_at,fee_type,fee_multiplier)
FROM mantik_kalshi_events WHERE observed_at <= :'cutoff';
SELECT json_build_array('result',market_ticker,observed_at,outcome)
FROM mantik_kalshi_results WHERE observed_at <= :'cutoff' AND recorded_at <= :'cutoff' AND settled_at <= :'cutoff';
COMMIT;
