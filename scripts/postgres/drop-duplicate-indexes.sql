-- Run with psql after index-audit.sql. Supply -v schema=... for a non-default schema.
-- This script deliberately checks definitions instead of inferring redundancy from idx_scan.
\set ON_ERROR_STOP on
\if :{?schema}
\else
\set schema public
\endif

\if :{?expected_database}
\else
\set expected_database isotope
\endif
SELECT current_database() = :'expected_database' AND NOT pg_is_in_recovery() AS correct_target \gset
\if :correct_target
\else
\echo Target database mismatch or standby.
\quit
\endif

SET lock_timeout = '5s';
SET statement_timeout = '60s';

SELECT format('DROP INDEX CONCURRENTLY IF EXISTS %I.%I', namespace.nspname, duplicate.relname)
FROM (VALUES
  ('markers', 'idx_markers_unique', 'markers_unique', true),
  ('tracks', 'idx_tracks_trackid', NULL, false),
  ('short_links', 'idx_short_links_target_lookup', NULL, false)
) AS known(table_name, index_name, kept_constraint, is_unique)
JOIN pg_namespace AS namespace ON namespace.nspname = :'schema'
JOIN pg_class AS table_relation ON table_relation.relnamespace = namespace.oid
  AND table_relation.relname = known.table_name
JOIN pg_index AS removed ON removed.indrelid = table_relation.oid
JOIN pg_class AS duplicate ON duplicate.oid = removed.indexrelid
  AND duplicate.relname = known.index_name AND duplicate.relkind = 'i' AND NOT duplicate.relispartition
WHERE NOT pg_is_in_recovery()
  AND NOT removed.indisprimary AND removed.indisunique = known.is_unique AND NOT removed.indisexclusion
  AND NOT removed.indisreplident AND NOT removed.indisclustered
  AND removed.indpred IS NULL AND removed.indexprs IS NULL
  AND NOT EXISTS (SELECT 1 FROM pg_constraint WHERE conindid = removed.indexrelid)
  AND EXISTS (
    SELECT 1
    FROM pg_index AS kept
    JOIN pg_class AS replacement ON replacement.oid = kept.indexrelid
    WHERE kept.indrelid = removed.indrelid AND kept.indexrelid <> removed.indexrelid
      AND kept.indisvalid AND kept.indisready AND kept.indislive AND kept.indisunique
      AND kept.indimmediate
      AND COALESCE(to_jsonb(kept)->>'indnullsnotdistinct', 'false') =
          COALESCE(to_jsonb(removed)->>'indnullsnotdistinct', 'false')
      AND kept.indpred IS NULL AND kept.indexprs IS NULL
      AND kept.indkey = removed.indkey AND kept.indclass = removed.indclass
      AND kept.indcollation = removed.indcollation AND kept.indoption = removed.indoption
      AND kept.indnatts = removed.indnatts AND kept.indnkeyatts = removed.indnkeyatts
      AND replacement.relam = duplicate.relam
      AND EXISTS (
        SELECT 1 FROM pg_constraint
        WHERE conindid = kept.indexrelid AND conrelid = kept.indrelid
          AND contype IN ('p', 'u') AND convalidated
          AND (known.kept_constraint IS NULL OR conname = known.kept_constraint)
      )
  )
ORDER BY duplicate.relname
\gexec
