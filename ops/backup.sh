#!/bin/sh
set -eu
umask 077
: "${PGHOST:?Set PostgreSQL host}"
: "${PGDATABASE:?Set PostgreSQL database}"
: "${PGUSER:?Set PostgreSQL user}"
: "${PGPASSFILE:?Set path to a protected pgpass file}"
: "${PGSSLMODE:=verify-full}"
export PGSSLMODE
[ "$#" -eq 1 ] || { echo "Usage: sh ops/backup.sh BACKUP_DIRECTORY" >&2; exit 2; }
dir=$1
mkdir -p "$dir"
stamp=$(date -u +%Y%m%dT%H%M%SZ)
dest="$dir/agentcorp-$stamp.dump"
[ ! -e "$dest" ] || { echo "Backup path already exists" >&2; exit 1; }
tmp=$(mktemp "$dir/.agentcorp-backup.XXXXXX")
trap 'rm -f "$tmp"' EXIT HUP INT TERM
pg_dump --format=custom --no-owner --no-acl --file="$tmp"
pg_restore --list "$tmp" >/dev/null
mv "$tmp" "$dest"
( cd "$dir"; sha256sum "$(basename "$dest")" >"$(basename "$dest").sha256" )
printf 'Backup created: %s\n' "$dest"
