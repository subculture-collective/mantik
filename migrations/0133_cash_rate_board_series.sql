-- The cash rate now comes from the Federal Reserve Board's H.15 release file
-- instead of FRED (#198). Board series identifiers contain a dot, such as
-- RIFSGFSM03_N.B, and the release's XML ZIP holds every H.15 series: it was
-- 4,291,867 bytes on 2026-12-04, above the earlier 4 MiB limit. Both checks
-- only widen, so every retained row still passes.
ALTER TABLE mantik_cash_rate_responses DROP CONSTRAINT mantik_cash_rate_responses_series_check;
ALTER TABLE mantik_cash_rate_responses ADD CONSTRAINT mantik_cash_rate_responses_series_check
    CHECK (series ~ '^[A-Z][A-Z0-9_.]{0,31}$');
ALTER TABLE mantik_cash_rate_responses DROP CONSTRAINT mantik_cash_rate_responses_body_check;
ALTER TABLE mantik_cash_rate_responses ADD CONSTRAINT mantik_cash_rate_responses_body_check
    CHECK (octet_length(body) BETWEEN 1 AND 16777216);
ALTER TABLE mantik_cash_rates DROP CONSTRAINT mantik_cash_rates_series_check;
ALTER TABLE mantik_cash_rates ADD CONSTRAINT mantik_cash_rates_series_check
    CHECK (series ~ '^[A-Z][A-Z0-9_.]{0,31}$');
