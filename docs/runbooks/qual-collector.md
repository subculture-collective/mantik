# Qualification collector (#168)

`mantik qual-collect` builds one qualification cycle's reviewed input from
retained bars, live quotes and a benchmark index computed from retained
bars, then submits it through the normal incubation runner. A cycle whose
session has passed — or whose bars/quotes are missing or stale — is
recorded as missed in `<journal>/qual-cycles.jsonl` and **never**
back-filled.

## Inputs

- **Declaration + assessment plan** already retained in the book database
  (forward declaration and plan IDs via `--declaration` / `--plan`).
- **Strategy template** (`--strategy-input`): a reviewed
  `IncubationStrategyInput` JSON holding the static compile config
  (library / expression / probe), sleeve, gate, risk and assets. Bars and
  corporate actions in the template are replaced from retained data; the
  compiled strategy identity must match the declaration.
- **Retained bars** in the database for every template asset (and the
  benchmark asset). Missing bars = missed cycle.
- **Live quotes** and calendar from Alpaca paper credentials
  (`--credentials-file`, mode 0600) using the configured feed.
- **Benchmark index**: from retained adjusted bars for the benchmark asset
  (default: first template asset), scaled from the last retained close to
  the live quote mid. Corporate actions are currently passed empty, so the
  index is price-return based until retained corporate actions are wired
  into the collector; this is documented here rather than hidden.

## Install (owner step)

```bash
mkdir -p ~/.config/systemd/user ~/.config/mantik
cp scripts/systemd/mantik-qual-collect.{service,timer} ~/.config/systemd/user/
# Edit ~/.config/mantik/qual-collect.env (DATABASE_URL, QUAL_* paths/ids,
# mode 0600) and the ExecStart paths in the service if your mantik binary
# is not at ~/.local/bin/mantik.
systemctl --user daemon-reload
systemctl --user enable --now mantik-qual-collect.timer
systemctl --user list-timers mantik-qual-collect.timer
```

The timer fires once per weekday shortly after the open. Journal records
(`collected` / `missed` / `failed`, one JSON line per attempt) land in
`<QUAL_JOURNAL>/qual-cycles.jsonl`; the broker journal lives in
`<QUAL_JOURNAL>/broker/`. Requires Docker/PostgreSQL (the book database)
reachable at `DATABASE_URL` and the service token only on the host —
credentials stay in the mode-0600 files above, never in Git.

Manual one-shot (same command the timer runs):

```bash
mantik qual-collect --database-env DATABASE_URL --declaration <id> \
  --plan <id> --strategy-input <template.json> \
  --credentials-file <paper-credentials.json> --journal <private-dir> \
  --account-id <alpaca-paper-account-id>
```
