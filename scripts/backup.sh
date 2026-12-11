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

# save <kind> <suffix>: encrypts stdin, copies it, checks the copy, drops old ones.
save() {
  local name="mantik-$1-$stamp.$2.age" sum copy
  age -r "$recipient" -o ".$name.partial"
  mv ".$name.partial" "$name"
  find . -maxdepth 1 -name "mantik-$1-*.age" | sort | head -n "-$keep" | xargs -r rm -f --
  if [[ -n "$remote" ]]; then
    sum="$(sha256sum <"$name")"
    copy="$(ssh -o BatchMode=yes "${remote%%:*}" "umask 077 && mkdir -p '${remote#*:}' && cd '${remote#*:}' &&
      cat >'.$name.partial' && mv '.$name.partial' '$name' &&
      find . -maxdepth 1 -name 'mantik-$1-*.age' | sort | head -n -$keep | xargs -r rm -f -- &&
      sha256sum <'$name'" <"$name")"
    [[ "$copy" == "$sum" ]] || { echo "backup.sh: $name differs on ${remote%%:*}" >&2; exit 1; }
  fi
  echo "backup.sh: $name, $(stat -c %s "$name") bytes"
}

docker exec "$container" pg_dump -U mantik -Fc mantik | save db dump

# Journals may gain a file while tar reads them, which it reports with 1.
IFS=: read -ra paths <<<"$BACKUP_PATHS"
{ tar --zstd --warning=no-file-changed --exclude='*.dump' --exclude='release-*' --exclude='*.lock' \
  -C / -cf - "${paths[@]#/}" || [[ $? -eq 1 ]]; } | save files tar.zst
