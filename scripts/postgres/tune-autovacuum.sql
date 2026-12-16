-- Apply on the primary after verifying free space on the data and WAL volumes.
-- This changes table settings without rewriting data or running a manual VACUUM.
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

BEGIN;
SET LOCAL lock_timeout = '5s';
SET LOCAL statement_timeout = '30s';

ALTER TABLE ONLY :"schema".markers SET (
  autovacuum_enabled = true,
  autovacuum_vacuum_threshold = 100000,
  autovacuum_vacuum_scale_factor = 0.01,
  autovacuum_analyze_threshold = 100000,
  autovacuum_analyze_scale_factor = 0.01
);

ALTER TABLE ONLY :"schema".environment_records SET (
  autovacuum_enabled = true,
  autovacuum_vacuum_threshold = 50000,
  autovacuum_vacuum_scale_factor = 0.02,
  autovacuum_analyze_threshold = 25000,
  autovacuum_analyze_scale_factor = 0.02
);

ALTER TABLE ONLY :"schema".realtime_measurements SET (
  autovacuum_enabled = true,
  autovacuum_vacuum_threshold = 10000,
  autovacuum_vacuum_scale_factor = 0.02,
  autovacuum_analyze_threshold = 5000,
  autovacuum_analyze_scale_factor = 0.02
);

COMMIT;
