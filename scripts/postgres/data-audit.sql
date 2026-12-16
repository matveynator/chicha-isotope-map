\set ON_ERROR_STOP on
\if :{?schema}
\else
\set schema public
\endif

BEGIN READ ONLY;
SET LOCAL statement_timeout = '10s';
SELECT pg_size_pretty(pg_database_size(current_database())) AS database_size;
SELECT stats.relname, stats.n_live_tup AS estimated_live, stats.n_dead_tup AS estimated_dead,
       stats.n_mod_since_analyze, stats.last_autovacuum, stats.last_autoanalyze,
       pg_size_pretty(pg_table_size(stats.relid)) AS table_size,
       pg_size_pretty(pg_indexes_size(stats.relid)) AS indexes_size, pg_class.reloptions
FROM pg_stat_user_tables AS stats
JOIN pg_class ON pg_class.oid = stats.relid
WHERE stats.schemaname = :'schema'
ORDER BY pg_total_relation_size(stats.relid) DESC;

SELECT relname, seq_scan, seq_tup_read, idx_scan, idx_tup_fetch,
       last_autovacuum, last_autoanalyze
FROM pg_stat_user_tables
WHERE schemaname = :'schema' AND relname IN ('markers', 'environment_records', 'realtime_measurements');

SELECT name, setting, unit, source FROM pg_settings
WHERE name LIKE 'autovacuum%' OR name IN ('track_counts', 'max_wal_size', 'wal_keep_size')
ORDER BY name;
SELECT count(*) AS transactions_older_than_5min
FROM pg_stat_activity WHERE xact_start < now() - interval '5 minutes';
SELECT slot_type, active, restart_lsn FROM pg_replication_slots;

-- Walk the leading key of environment_records instead of grouping the whole table.
-- The first 512 keys per kind are a bounded sample. Size is the sampled payload only.
WITH RECURSIVE kinds(kind, ordinal) AS (
  SELECT (SELECT kind FROM :"schema".environment_records ORDER BY kind LIMIT 1), 1
  UNION ALL
  SELECT (SELECT records.kind FROM :"schema".environment_records AS records
          WHERE records.kind > kinds.kind ORDER BY records.kind LIMIT 1), ordinal + 1
  FROM kinds WHERE kind IS NOT NULL AND ordinal < 256
)
SELECT kinds.kind, count(*) AS sampled_rows,
       sum(pg_column_size(sample.payload)) AS sample_payload_bytes,
       count(*) FILTER (WHERE sample.payload = '-1' AND
         kinds.kind IN ('track-refresh','track-weather','track-terrain-analysis')) AS completed_queue_entries
FROM kinds
CROSS JOIN LATERAL (
  SELECT payload FROM :"schema".environment_records
  WHERE kind = kinds.kind ORDER BY record_key LIMIT 512
) AS sample
GROUP BY kinds.kind ORDER BY kinds.kind;

-- Only these kinds use decimal measurement IDs or live:<id> in the current code.
-- Hashed marker cards, spectra and provider caches have separate key domains.
WITH sampled AS MATERIALIZED (
  SELECT kinds.kind, sample.record_key
  FROM (VALUES ('measurement'), ('recovered-original'), ('measurement-terrain'), ('flight')) AS kinds(kind)
  CROSS JOIN LATERAL (
    SELECT record_key FROM :"schema".environment_records
    WHERE kind = kinds.kind ORDER BY record_key LIMIT 1024
  ) AS sample
), source_keys AS (
  SELECT kind, record_key, record_key LIKE 'live:%' AS live,
         CASE WHEN regexp_replace(record_key, '^live:', '') ~ '^[0-9]{1,19}$'
              THEN regexp_replace(record_key, '^live:', '')::numeric END AS reference_id
  FROM sampled
), checked AS (
  SELECT kind, live, CASE WHEN reference_id BETWEEN 1 AND 9223372036854775807
                          THEN reference_id::bigint END AS reference_id
  FROM source_keys
)
SELECT kind, count(*) AS sampled,
       count(*) FILTER (WHERE reference_id IS NULL) AS other_key,
       count(*) FILTER (WHERE reference_id IS NOT NULL AND
         CASE WHEN live THEN NOT EXISTS (SELECT 1 FROM :"schema".realtime_measurements WHERE id = reference_id)
              ELSE NOT EXISTS (SELECT 1 FROM :"schema".markers WHERE id = reference_id AND zoom = 0)
         END) AS missing_source_sample
FROM checked GROUP BY kind ORDER BY kind;

WITH sampled AS MATERIALIZED (
  SELECT trackid FROM :"schema".tracks ORDER BY trackid LIMIT 1000
)
SELECT count(*) AS registry_sample,
       count(*) FILTER (WHERE NOT EXISTS
         (SELECT 1 FROM :"schema".markers WHERE markers.trackid = sampled.trackid AND zoom = 0)) AS without_raw_rows
FROM sampled;

WITH sampled AS MATERIALIZED (
  SELECT track_id, status FROM :"schema".import_history
  ORDER BY source, source_id LIMIT 1000
)
SELECT status, count(*) AS sampled,
       count(*) FILTER (WHERE track_id IS NOT NULL AND NOT EXISTS
         (SELECT 1 FROM :"schema".markers WHERE markers.trackid = sampled.track_id AND zoom = 0)) AS missing_track
FROM sampled GROUP BY status ORDER BY status;

SELECT task, status, updated_at FROM :"schema".maintenance_state ORDER BY task LIMIT 100;

\if :{?track_id}
-- Inspect one known track. The derived point should refer to a raw sample
-- with the same measured fields. The check does not choose cell winners.
SELECT derived.zoom, count(*) AS rows,
       count(*) FILTER (WHERE derived.zoom > 0 AND NOT EXISTS (
         SELECT 1 FROM :"schema".markers AS raw
         WHERE raw.trackid = derived.trackid AND raw.zoom = 0
           AND raw.date = derived.date AND raw.lat = derived.lat AND raw.lon = derived.lon
           AND raw.doserate = derived.doserate AND raw.countrate IS NOT DISTINCT FROM derived.countrate
           AND raw.speed IS NOT DISTINCT FROM derived.speed
       )) AS derived_without_exact_raw
FROM :"schema".markers AS derived
WHERE derived.trackid = :'track_id'
GROUP BY derived.zoom ORDER BY derived.zoom;
\endif

COMMIT;
