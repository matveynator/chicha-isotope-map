\set ON_ERROR_STOP on
\if :{?schema}
\else
\set schema public
\endif

BEGIN READ ONLY;
SET LOCAL statement_timeout = '10s';

SELECT current_database() AS database, pg_is_in_recovery() AS replica,
       stats_reset AS database_stats_reset, current_setting('track_counts') AS track_counts
FROM pg_stat_database
WHERE datname = current_database();

SELECT stats.schemaname AS schema, stats.relname AS relation, stats.indexrelname AS index,
       stats.indexrelid AS index_oid, pg_relation_size(stats.indexrelid) AS bytes,
       pg_size_pretty(pg_relation_size(stats.indexrelid)) AS size,
       stats.idx_scan, to_jsonb(stats)->>'last_idx_scan' AS last_idx_scan,
       stats.idx_tup_read, stats.idx_tup_fetch, COALESCE(io.idx_blks_read, 0) AS blocks_read,
       COALESCE(io.idx_blks_hit, 0) AS buffer_hits,
       catalog.indisvalid, catalog.indisready, catalog.indisprimary, catalog.indisunique,
       catalog.indisreplident, catalog.indisexclusion, index_relation.relispartition,
       EXISTS (SELECT 1 FROM pg_constraint WHERE conindid = stats.indexrelid) AS backs_constraint,
       pg_get_indexdef(stats.indexrelid) AS definition
FROM pg_stat_user_indexes AS stats
JOIN pg_index AS catalog ON catalog.indexrelid = stats.indexrelid
JOIN pg_class AS index_relation ON index_relation.oid = stats.indexrelid
LEFT JOIN pg_statio_user_indexes AS io ON io.indexrelid = stats.indexrelid
ORDER BY bytes DESC, stats.indexrelid;

-- A matching leading key identifies candidates for plan comparison. A narrower
-- index can still be faster, so this report never emits DROP statements.
WITH btree_indexes AS (
  SELECT catalog.*, stats.schemaname, stats.relname, stats.indexrelname, stats.idx_scan,
         pg_relation_size(stats.indexrelid) AS bytes
  FROM pg_stat_user_indexes AS stats
  JOIN pg_index AS catalog ON catalog.indexrelid = stats.indexrelid
  JOIN pg_class AS index_relation ON index_relation.oid = stats.indexrelid
  JOIN pg_am AS access_method ON access_method.oid = index_relation.relam
  WHERE access_method.amname = 'btree' AND catalog.indisvalid AND catalog.indisready
    AND catalog.indislive AND catalog.indpred IS NULL AND catalog.indexprs IS NULL
)
SELECT shorter.schemaname AS schema, shorter.relname AS relation,
       shorter.indexrelname AS candidate, shorter.bytes AS candidate_bytes,
       shorter.idx_scan AS candidate_scans,
       longer.indexrelname AS covering_index, longer.bytes AS covering_bytes,
       longer.idx_scan AS covering_scans,
       CASE WHEN longer.indnkeyatts = shorter.indnkeyatts
            THEN 'same keys' ELSE 'leading keys' END AS overlap
FROM btree_indexes AS shorter
JOIN btree_indexes AS longer
  ON longer.indrelid = shorter.indrelid AND longer.indexrelid <> shorter.indexrelid
 AND longer.indnkeyatts >= shorter.indnkeyatts
 AND (longer.indnkeyatts > shorter.indnkeyatts OR longer.indisunique OR longer.indexrelid > shorter.indexrelid)
WHERE NOT shorter.indisprimary AND NOT shorter.indisunique AND NOT shorter.indisexclusion
  AND NOT shorter.indisreplident AND NOT shorter.indisclustered
  AND shorter.indnatts = shorter.indnkeyatts
  AND NOT EXISTS (SELECT 1 FROM pg_constraint WHERE conindid = shorter.indexrelid)
  AND NOT EXISTS (
    SELECT 1
    FROM generate_series(0, shorter.indnkeyatts - 1) AS positions(key_position)
    WHERE shorter.indkey[key_position] IS DISTINCT FROM longer.indkey[key_position]
       OR shorter.indclass[key_position] IS DISTINCT FROM longer.indclass[key_position]
       OR shorter.indcollation[key_position] IS DISTINCT FROM longer.indcollation[key_position]
       OR shorter.indoption[key_position] IS DISTINCT FROM longer.indoption[key_position]
  )
ORDER BY shorter.bytes DESC, shorter.indexrelid, longer.indexrelid;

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
