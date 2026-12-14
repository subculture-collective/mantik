-- Keep comparison evidence outside the hashed model payload. NULL means
-- the forecast predates benchmark collection.
ALTER TABLE mantik_kalshi_weather_predictions ADD COLUMN IF NOT EXISTS benchmark jsonb;
ALTER TABLE mantik_kalshi_claims_predictions ADD COLUMN IF NOT EXISTS benchmark jsonb;
