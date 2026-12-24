# Daily cleanup

Mantik saves every provider response to a private directory before it reads it.
It then stores what it needs in the database or in small marker files, and does
not need the response again. These files add up: about 1 GB a day with 13
Bluesky watches, and every nightly backup copies them all. Packed, a day takes a
few megabytes, because most responses repeat.

[`scripts/cleanup.sh`](../../scripts/cleanup.sh) keeps them small. Once a day,
for each source you list, it:

1. packs each day's files into one archive, `DAY.tar.zst`, when they are at
   least two full days old;
2. reads the archive back and compares every file with the original, then
   removes the originals. If anything differs, it stops and removes nothing;
3. deletes archives older than `CLEANUP_KEEP_DAYS`. This cannot be undone.

It touches only the file names you list. The database, order records, quotes
behind paper trades and marker files (`retained-*`, `deleted-*`, `filing-*`,
`market-*`) stay as they are.

A Bluesky or SEC response that arrives again unchanged after its file was
packed is saved once more. Nothing else changes for the running service.

## Install

1. Write `~/.config/mantik/cleanup.env`, mode 0600:

   | Variable | Value |
   | --- | --- |
   | `CLEANUP_RAW` | What to clean up: `/absolute/directory/pattern`, separated by `:` |
   | `CLEANUP_PACKS` | A private directory for the archives, outside `BACKUP_PATHS` |
   | `CLEANUP_KEEP_DAYS` | Optional: days to keep an archive (365) |

   These patterns are safe to list:

   | Directory | Pattern |
   | --- | --- |
   | `--social-bluesky-journal`, `--sec-copy-journal` | `raw-*` |
   | `--kalshi-journal`, `--kalshi-weather-journal`, `--kalshi-claims-journal` | `capture-*` |
   | `--market-scan-journal`, `--theory-check-journal`, `--daily-bars-journal` | `daily-*` |

   Do not list `capture-*` in an Alpaca collector or trading journal: Mantik
   reads those again.

2. Install the script and the timer:

   ```bash
   install -m 755 scripts/cleanup.sh ~/.local/share/mantik/cleanup.sh
   cp scripts/systemd/mantik-cleanup.{service,timer} ~/.config/systemd/user/
   systemctl --user daemon-reload
   systemctl --user enable --now mantik-cleanup.timer
   ```

It runs at 05:15, after the nightly backup.

The archives are the only copy after 14 nights, when the last backup that still
holds the loose files is replaced.

## Read a packed file

```bash
tar --zstd -tf PACKS/bluesky-journal/2026-12-20.tar.zst
tar --zstd -xf PACKS/bluesky-journal/2026-12-20.tar.zst -C /some/empty/directory
```
