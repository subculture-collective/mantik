-- Run with psql -XqAt -v ON_ERROR_STOP=1 against a frozen natural archive.
SET TIME ZONE 'UTC';
WITH predictions AS (
  SELECT 'Weather' AS family, id, market_ticker, model_version, as_of, close_time,
         recorded_at, probability, payload, benchmark FROM mantik_kalshi_weather_predictions
  UNION ALL
  SELECT 'Claims', id, market_ticker, model_version, as_of, close_time,
         recorded_at, probability, payload, benchmark FROM mantik_kalshi_claims_predictions
), forecasts AS (
  SELECT family, market_ticker, id, json_build_object(
    'ID',id,'MarketTicker',market_ticker,'ModelVersion',model_version,
    'AsOf',as_of,'CloseTime',close_time,'RecordedAt',recorded_at,
    'Probability',probability,'Payload',convert_from(payload,'UTF8')::json,'Benchmark',benchmark) AS row_data
  FROM predictions WHERE recorded_at >= '2026-12-18' AND recorded_at < '2027-01-16'
), markets AS (
  SELECT * FROM mantik_kalshi_markets WHERE ticker IN (SELECT market_ticker FROM forecasts)
  AND observed_at >= '2026-12-18' AND observed_at < '2027-01-16'
), finals AS (
  SELECT market_ticker, observed_at, outcome, reason, settled_at, source, original, sha256
  FROM mantik_kalshi_results WHERE observed_at < '2027-02-16' AND recorded_at < '2027-02-16'
  UNION ALL
  SELECT market_ticker, observed_at, CASE WHEN (payload->>'Yes')::boolean THEN 'yes' ELSE 'no' END,
    '', (payload->>'SettledAt')::timestamptz, 'markets', payload->>'Original', payload->>'SHA256'
  FROM mantik_kalshi_weather_settlements WHERE observed_at < '2027-02-16'
    AND recorded_at < '2027-02-16'
    AND market_ticker IN (SELECT market_ticker FROM forecasts WHERE family='Weather')
)
SELECT json_build_object(
  'Origin','natural',
  'Weather',(SELECT json_agg(row_data ORDER BY id) FROM forecasts WHERE family='Weather'),
  'Claims',(SELECT json_agg(row_data ORDER BY id) FROM forecasts WHERE family='Claims'),
  'Markets',(SELECT json_agg(payload ORDER BY ticker,observed_at) FROM markets),
  'Books',(SELECT json_agg(payload ORDER BY market_ticker,observed_at)
    FROM mantik_kalshi_order_books WHERE market_ticker IN (SELECT market_ticker FROM forecasts)
    AND observed_at >= '2026-12-18' AND observed_at < '2027-01-16'),
  'Events',(SELECT json_agg(json_build_object('EventTicker',event_ticker,'ObservedAt',observed_at,
    'Original',original,'SHA256',sha256) ORDER BY event_ticker,observed_at)
    FROM mantik_kalshi_events WHERE event_ticker IN (SELECT payload->>'EventTicker' FROM markets)
    AND observed_at >= '2026-12-18' AND observed_at < '2027-01-16'),
  'Trades',(SELECT json_agg(json_build_object('TradeID',trade_id,'MarketTicker',market_ticker,
    'SeriesTicker',series_ticker,'CreatedAt',created_at,'Original',original,
    'PageSHA256',page_sha256,'ObservedAt',observed_at) ORDER BY created_at,trade_id)
    FROM mantik_kalshi_trades WHERE market_ticker IN (SELECT market_ticker FROM forecasts)
    AND observed_at >= '2026-12-18' AND observed_at < '2027-01-16'),
  'Results',(SELECT json_agg(json_build_object('MarketTicker',market_ticker,'ObservedAt',observed_at,
    'Outcome',outcome,'Reason',reason,'SettledAt',settled_at,'Source',source,
    'Original',original,'SHA256',sha256) ORDER BY market_ticker,observed_at,sha256)
    FROM finals WHERE market_ticker IN (SELECT market_ticker FROM forecasts))
);
