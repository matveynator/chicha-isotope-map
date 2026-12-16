\set ON_ERROR_STOP on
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

COMMIT;
