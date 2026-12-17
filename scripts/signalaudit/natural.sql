-- Run with psql -XqAt -v ON_ERROR_STOP=1 on an authorized natural snapshot.
BEGIN ISOLATION LEVEL REPEATABLE READ READ ONLY;
SET LOCAL TIME ZONE 'UTC';
SELECT json_build_object(
  'Window', json_build_object(
    'ExportedAt', transaction_timestamp(),
    'Trials', (SELECT json_agg(payload ORDER BY id) FROM mantik_forward_trials),
    'Kalshi', (SELECT json_agg(payload ORDER BY id) FROM mantik_kalshi_forward_trials),
    'Outcomes', (SELECT json_agg(payload ORDER BY trial_id) FROM mantik_forward_trial_outcomes)),
  'Journal', (SELECT convert_from(payload,'UTF8')::json FROM mantik_social_watch_journal WHERE singleton),
  'Cases', (SELECT coalesce(jsonb_agg(convert_from(payload,'UTF8')::jsonb->'dispatch' ORDER BY sequence),'[]')
            FROM mantik_social_archive WHERE kind='sec_case')
           || coalesce(payload #> '{routing,sec_market_dispatches}', '[]'::jsonb),
  'Books', (SELECT json_agg(coalesce(h.state,json_build_object(
      'Config', b.config, 'Version', e.version, 'Events', e.events)) ORDER BY b.id)
    FROM mantik_capped_books b LEFT JOIN mantik_capped_book_heads h ON h.book_id=b.id
    CROSS JOIN LATERAL (
      SELECT coalesce(max(sequence),0) AS version, json_agg(payload ORDER BY sequence) AS events
      FROM mantik_capped_book_events WHERE book_id=b.id
    ) e))
FROM mantik_state WHERE id='demo';
COMMIT;
