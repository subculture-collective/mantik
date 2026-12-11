#!/usr/bin/env bash
# Nightly backup of what Mantik cannot rebuild: its database, and the private
# files that hold its settings, journals and notes. Both are encrypted to an age
# key, kept for 14 nights here and, when BACKUP_REMOTE is set, on another host.
# See docs/runbooks/backup.md for the settings and the restore.
set -euo pipefail
umask 077

: "${BACKUP_DIR:?}" "${BACKUP_RECIPIENT_FILE:?}" "${BACKUP_PATHS:?}"
container="${BACKUP_CONTAINER:-mantik-dev-postgres-1}"
remote="${BACKUP_REMOTE:-}" # host:/absolute/directory
keep=14
recipient="$(grep -o 'age1[0-9a-z]*' "$BACKUP_RECIPIENT_FILE" | head -n 1)"
stamp="$(date -u +%Y%m%dT%H%M%SZ)"
mkdir -p "$BACKUP_DIR"
cd "$BACKUP_DIR"

ssh_options=(-o BatchMode=yes -o ConnectTimeout=30 -o ServerAliveInterval=30 -o ServerAliveCountMax=4)
trap 'rm -f -- .mantik-*.partial' EXIT

# save <kind> <suffix>: encrypts stdin to a partial file. The caller keeps it
# only if the whole pipeline succeeded, so a failed dump never replaces a good
# backup.
save() {
  age -r "$recipient" -o ".mantik-$1-$stamp.$2.age.partial"
}

# keep <kind> <suffix>: names the partial file, copies and checks it, then
# drops old ones. The other host drops its old ones only after its copy
# matches.
keep() {
  local name="mantik-$1-$stamp.$2.age" sum
  mv ".$name.partial" "$name"
  find . -maxdepth 1 -name "mantik-$1-*.age" | sort | head -n "-$keep" | xargs -r rm -f --
  if [[ -n "$remote" ]]; then
    sum="$(sha256sum <"$name")"
    ssh "${ssh_options[@]}" "${remote%%:*}" "umask 077 && mkdir -p '${remote#*:}' && cd '${remote#*:}' &&
      cat >'.$name.partial' && [ \"\$(sha256sum <'.$name.partial')\" = '$sum' ] &&
      mv '.$name.partial' '$name' &&
      find . -maxdepth 1 -name 'mantik-$1-*.age' | sort | head -n -$keep | xargs -r rm -f --" <"$name" ||
      { echo "backup.sh: copying $name to ${remote%%:*} failed" >&2; exit 1; }
  fi
  echo "backup.sh: $name, $(stat -c %s "$name") bytes"
}

docker exec "$container" pg_dump -U mantik -Fc mantik | save db dump
keep db dump

# Journals may gain a file while tar reads them, which it reports with 1; any
# other failure fails the pipeline. A linked path is saved as its target.
IFS=: read -ra paths <<<"$BACKUP_PATHS"
targets=()
for path in "${paths[@]}"; do targets+=("$(readlink -e "$path")"); done
{ tar --zstd --warning=no-file-changed --exclude='*.dump' --exclude='release-*' --exclude='*.lock' \
  -C / -cf - "${targets[@]#/}" || [[ $? -eq 1 ]]; } | save files tar.zst
keep files tar.zst
