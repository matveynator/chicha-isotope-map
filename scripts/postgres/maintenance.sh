#!/usr/bin/env bash
set -euo pipefail

mode=${1:-audit}
case "$mode" in
  audit|duplicates|autovacuum|completed-jobs) ;;
  *) printf 'Usage: %s [audit|duplicates|autovacuum|completed-jobs]\n' "$0" >&2; exit 2 ;;
esac
maintenance_directory=$(cd -- "$(dirname -- "${BASH_SOURCE[0]}")" && pwd)
maintenance_database=${PGDATABASE:-isotope}
maintenance_schema=${PELORA_PG_SCHEMA:-public}
maintenance_psql=(psql -X --no-password -d "$maintenance_database" -v ON_ERROR_STOP=1
                  -v "schema=$maintenance_schema" -v "expected_database=$maintenance_database")
if [[ "$mode" == audit ]]; then
  if [[ -n ${PELORA_PG_TRACK:-} ]]; then
    maintenance_psql+=(-v "track_id=$PELORA_PG_TRACK")
  fi
  "${maintenance_psql[@]}" -f "$maintenance_directory/index-audit.sql" -f "$maintenance_directory/data-audit.sql"
  exit
fi

# Only the database host can verify free space for its data, index and WAL files.
if [[ $("${maintenance_psql[@]}" -Atc "SELECT inet_server_addr() IS NULL AND NOT pg_is_in_recovery()") != t ]]; then
  printf 'Run maintenance on the primary through its local PostgreSQL Unix socket.\n' >&2
  exit 1
fi
maintenance_data_directory=$("${maintenance_psql[@]}" -Atc 'SHOW data_directory')
if [[ ! -d "$maintenance_data_directory/pg_wal" ]]; then
  printf 'Cannot inspect PostgreSQL data and WAL filesystems.\n' >&2
  exit 1
fi
maintenance_minimum_mib=${PELORA_PG_MIN_FREE_MIB:-0}
if [[ ! $maintenance_minimum_mib =~ ^[0-9]{1,9}$ ]]; then
  printf 'PELORA_PG_MIN_FREE_MIB must be a nonnegative integer.\n' >&2
  exit 2
fi
maintenance_tablespaces=$("${maintenance_psql[@]}" -Atc "
  SELECT DISTINCT pg_tablespace_location(oid) FROM pg_tablespace
  WHERE pg_tablespace_location(oid) <> ''")
maintenance_paths=("$maintenance_data_directory" "$maintenance_data_directory/pg_wal")
while IFS= read -r maintenance_path; do
  [[ -z "$maintenance_path" ]] || maintenance_paths+=("$maintenance_path")
done <<< "$maintenance_tablespaces"
maintenance_free=$(df -Pk "${maintenance_paths[@]}")
printf '%s\n' "$maintenance_free"
if ! awk -v minimum="$maintenance_minimum_mib" 'NR > 1 && ($4 <= 0 || $4 < minimum*1024) {bad=1} END {exit bad}' <<< "$maintenance_free"; then
  printf 'A PostgreSQL filesystem is below the specified free-space floor.\n' >&2
  exit 1
fi

case "$mode" in
  duplicates)
    "${maintenance_psql[@]}" -f "$maintenance_directory/drop-duplicate-indexes.sql"
    ;;
  autovacuum)
    "${maintenance_psql[@]}" -f "$maintenance_directory/tune-autovacuum.sql"
    ;;
  completed-jobs)
    "${maintenance_psql[@]}" -v apply=on -f "$maintenance_directory/cleanup-completed-jobs.sql"
    ;;
esac
