#!/usr/bin/env bash
# Daily cleanup of raw provider responses. Mantik stores what it needs from a
# response when it arrives, and never needs the file again. This packs each
# day's files into one archive once they are two full days old, checks the
# archive against them, removes them, and drops archives past CLEANUP_KEEP_DAYS.
# See docs/runbooks/cleanup.md for the settings.
set -euo pipefail
umask 077
export TZ=UTC LC_ALL=C

: "${CLEANUP_RAW:?}" "${CLEANUP_PACKS:?}"
keep="${CLEANUP_KEEP_DAYS:-365}"
[[ "$keep" =~ ^[1-9][0-9]*$ ]] || { echo "cleanup.sh: CLEANUP_KEEP_DAYS must be a number of days" >&2; exit 1; }
newest="$(date -d '2 days ago' +%F)" # files from this day on stay loose
oldest="$(date -d "$keep days ago" +%F)"

mkdir -p "$CLEANUP_PACKS"
exec 9>"$CLEANUP_PACKS/.lock"
flock -n 9 || { echo "cleanup.sh: already running" >&2; exit 1; }
work="$(mktemp -d)"
trap 'rm -rf -- "$work"' EXIT

# pack <dir> <packs> <day>: archives the files named in $work/list, and removes
# them only after the archive reads back as the same files with the same bytes.
pack() {
  local dir="$1" packs="$2" day="$3" partial="$2/.partial" name="$3.tar.zst" n=1 count
  count="$(tr -dc '\0' <"$work/list" | wc -c)"
  tar -C "$dir" --null --verbatim-files-from -T "$work/list" -cf - | zstd -q -f -10 --long=27 -T2 -o "$partial"
  zstd -dcq "$partial" | tar -C "$dir" -df -
  [[ "$(zstd -dcq "$partial" | tar -tf - | wc -l)" == "$count" ]]
  while [[ -e "$packs/$name" ]]; do n=$((n + 1)); name="$day.$n.tar.zst"; done
  sync "$partial"
  mv "$partial" "$packs/$name"
  sync "$packs"
  (cd "$dir" && xargs -0 rm -f -- <"$work/list")
  echo "cleanup.sh: ${packs##*/}/$name, $count files, $(stat -c %s "$packs/$name") bytes"
}

IFS=: read -ra sources <<<"$CLEANUP_RAW"
for source in "${sources[@]}"; do
  dir="${source%/*}" pattern="${source##*/}" packs="$CLEANUP_PACKS/$(basename "${source%/*}")"
  mkdir -p "$packs"
  # In inode order, because reading thousands of small files in name order is
  # slow on a spinning disk.
  find "$dir" -maxdepth 1 -type f -name "$pattern" ! -newermt "$newest" -printf '%TY-%Tm-%Td %i %f\0' |
    sort -z -k1,1 -k2,2n >"$work/all"
  for day in $(tr '\0' '\n' <"$work/all" | cut -d' ' -f1 | uniq); do
    grep -z "^$day " "$work/all" | cut -z -d' ' -f3- >"$work/list"
    pack "$dir" "$packs" "$day"
  done
  for old in "$packs"/*.tar.zst; do
    day="${old##*/}"
    if [[ -e "$old" && "${day:0:10}" < "$oldest" ]]; then
      rm -f -- "$old"
      echo "cleanup.sh: removed ${packs##*/}/$day"
    fi
  done
done
