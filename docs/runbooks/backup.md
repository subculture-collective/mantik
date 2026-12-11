# Nightly backup

[`scripts/backup.sh`](../../scripts/backup.sh) backs up what Mantik cannot
rebuild: its database, and the private files that hold its settings, journals
and notes. It encrypts both to an [age](https://age-encryption.org) key and
keeps 14 nights here and on another host. It fails if the other host's copy
differs.

## Install

1. Write `~/.config/mantik/backup.env`, mode 0600:

   | Variable | Value |
   | --- | --- |
   | `BACKUP_DIR` | A private directory for the backups, on another disk than the database |
   | `BACKUP_RECIPIENT_FILE` | A file holding the age public key |
   | `BACKUP_PATHS` | The files and directories to keep, absolute and separated by `:` |
   | `BACKUP_REMOTE` | Optional: `host:/absolute/directory` for the second copy, over SSH |
   | `BACKUP_CONTAINER` | Optional: the database container (`mantik-dev-postgres-1`) |

   Keep `~/.config/mantik`, `~/.local/state/mantik`, the deploy directory and
   any journal outside them. Database dumps, release downloads and lock files
   inside those are left out.

2. Install the script and the timer:

   ```bash
   install -m 755 scripts/backup.sh ~/.local/share/mantik/backup.sh
   cp scripts/systemd/mantik-backup.{service,timer} ~/.config/systemd/user/
   systemctl --user daemon-reload
   systemctl --user enable --now mantik-backup.timer
   systemctl --user start mantik-backup      # the first backup, now
   ```

## Restore

`KEY` is the file with the age secret key. Restore the database into an empty
one:

```bash
age -d -i KEY mantik-db-STAMP.dump.age |
  docker exec -i CONTAINER pg_restore -U mantik -d mantik --no-owner --exit-on-error
```

List the files, then extract the ones you need. Their paths start at `/`.

```bash
age -d -i KEY mantik-files-STAMP.tar.zst.age | tar --zstd -tf -
age -d -i KEY mantik-files-STAMP.tar.zst.age | tar --zstd -xf - -C /some/empty/directory
```

Stop the supervisor and the service before you put files back in place.
