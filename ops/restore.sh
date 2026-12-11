#!/bin/sh
set -eu
umask 077
: "${PGHOST:?Set PostgreSQL host}"
: "${PGDATABASE:?Set empty restore target database}"
: "${PGUSER:?Set PostgreSQL user}"
: "${PGPASSFILE:?Set path to a protected pgpass file}"
: "${PGSSLMODE:=verify-full}"
export PGSSLMODE
[ "$#" -eq 1 ] || { echo "Usage: sh ops/restore.sh BACKUP_FILE" >&2; exit 2; }
[ "${AGENTCORP_RESTORE_CONFIRM:-}" = "$PGDATABASE" ] || { echo "Set AGENTCORP_RESTORE_CONFIRM to the empty target database name" >&2; exit 2; }
archive=$1
dir=$(dirname "$archive"); file=$(basename "$archive")
( cd "$dir"; sha256sum --check "$file.sha256" )
pg_restore --list "$archive" >/dev/null
objects=$(psql -X -v ON_ERROR_STOP=1 -Atc "SELECT count(*) FROM pg_class c JOIN pg_namespace n ON n.oid=c.relnamespace WHERE n.nspname NOT IN ('pg_catalog','information_schema') AND n.nspname NOT LIKE 'pg_%' AND c.relkind IN ('r','p','v','m','S','f')")
[ "$objects" = 0 ] || { echo "Refusing to restore into a nonempty database" >&2; exit 1; }
pg_restore --exit-on-error --single-transaction --no-owner --no-acl --dbname="$PGDATABASE" "$archive"
psql -X -v ON_ERROR_STOP=1 -c 'SELECT max(version) AS schema_version FROM ac_schema_version'
echo 'Restore complete. Start an isolated instance with the original master key and verify tenant isolation before any traffic.'
