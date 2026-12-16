-- Default mode previews one batch. Set -v apply=on to remove that class of entries.
\set ON_ERROR_STOP on
\if :{?schema}
\else
\set schema public
\endif
\if :{?expected_database}
\else
\set expected_database isotope
\endif
\if :{?apply}
\else
\set apply off
\endif
SELECT current_database() = :'expected_database' AND NOT pg_is_in_recovery() AS correct_target \gset
\if :correct_target
\else
\echo Target database mismatch or standby.
\quit
\endif

BEGIN;
SET LOCAL lock_timeout = '5s';
SET LOCAL statement_timeout = '10s';
-- Materialize only a bounded set. Provider counters are used by UTC date.
-- A completed terrain-analysis marker only suppresses processing this same job.
WITH selected AS MATERIALIZED (
  SELECT kind, record_key, version
  FROM :"schema".environment_records
  WHERE version < (extract(epoch FROM statement_timestamp() - interval '30 days') * 1000000000)::bigint
    AND ((kind = 'track-terrain-analysis' AND payload = '-1')
      OR (kind = 'environment-quota' AND record_key ~ ':[0-9]{4}-[0-9]{2}-[0-9]{2}$'
        AND right(record_key,10) COLLATE "C" < to_char((statement_timestamp() AT TIME ZONE 'UTC')::date - 30, 'YYYY-MM-DD')))
  ORDER BY kind, record_key LIMIT 1000
  FOR UPDATE SKIP LOCKED
), removed AS (
  DELETE FROM :"schema".environment_records AS records
  USING selected
  WHERE records.kind = selected.kind AND records.record_key = selected.record_key
    AND records.version = selected.version
    AND :'apply'::boolean
  RETURNING records.kind
)
SELECT kind, count(*) AS batch_rows, (SELECT count(*) FROM removed WHERE removed.kind = selected.kind) AS removed_rows
FROM selected GROUP BY kind ORDER BY kind;

COMMIT;
