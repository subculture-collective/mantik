-- Fixed receipt cutoff. Return public observation clocks only.
BEGIN ISOLATION LEVEL REPEATABLE READ READ ONLY;
SET LOCAL TIME ZONE 'UTC';
WITH predictions AS (
 SELECT market_ticker,convert_from(payload,'UTF8')::jsonb AS p
 FROM mantik_kalshi_weather_predictions
 WHERE recorded_at <= '2026-12-14 07:30Z'
), clocks AS (
 SELECT DISTINCT market_ticker, p->>'Station' AS station,
    ((source->>'Original')::jsonb#>>'{properties,generatedAt}')::timestamptz AS generated,
    (source->>'ObservedAt')::timestamptz AS receipt
 FROM predictions, jsonb_array_elements(p->'Evidence') source
 WHERE source->>'URL' LIKE '%weather.gov%'
)
SELECT station,generated,min(receipt),count(distinct c.market_ticker) AS thresholds,
 count(distinct t.trade_id) AS nearby_prints,
 array_agg(distinct t.created_at ORDER BY t.created_at) FILTER (WHERE t.trade_id IS NOT NULL) AS print_times,
 array_agg(distinct b.observed_at ORDER BY b.observed_at) FILTER (WHERE b.observed_at IS NOT NULL) AS prior_book_times,
 count(distinct b.market_ticker) AS prior_books
FROM clocks c
LEFT JOIN mantik_kalshi_trades t ON t.market_ticker=c.market_ticker
 AND t.created_at BETWEEN generated-interval '15 minutes' AND generated+interval '15 minutes'
 AND t.observed_at <= '2026-12-14 07:30Z'
LEFT JOIN mantik_kalshi_order_books b ON b.market_ticker=c.market_ticker
 AND b.observed_at >= generated-interval '15 minutes' AND b.observed_at < generated
WHERE generated IS NOT NULL
GROUP BY station,generated ORDER BY generated;

SELECT v.week_ending,v.released_at,v.observed_at,count(distinct t.trade_id) AS nearby_prints
FROM mantik_kalshi_claims_values v
LEFT JOIN mantik_kalshi_trades t ON t.series_ticker='KXJOBLESSCLAIMS'
 AND t.created_at BETWEEN v.released_at-interval '15 minutes' AND v.released_at+interval '15 minutes'
 AND t.observed_at <= '2026-12-14 07:30Z'
WHERE v.kind='advance' AND v.released_at >= '2026-12-03 00:00 America/New_York'
 AND v.observed_at <= '2026-12-14 07:30Z'
GROUP BY v.week_ending,v.released_at,v.observed_at ORDER BY v.released_at;

SELECT close_time,count(distinct market_ticker)
FROM mantik_kalshi_claims_predictions
WHERE recorded_at <= '2026-12-14 07:30Z' GROUP BY close_time;
COMMIT;
