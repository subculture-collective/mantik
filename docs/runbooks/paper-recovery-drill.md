# Paper recovery drill

This drill closes the remaining delivery of
[#26](https://github.com/subculture-collective/mantik/issues/26). It runs the
exact release against Alpaca **paper** during a regular session, opens small
lifecycle-probe positions on a fresh capped book, and stops the process at
named points before and after each order, fill and protective exit. After
each stop it recovers and checks that no order was sent twice and no
obligation was lost. It also backs up and restores the book and its journal
while an obligation is pending, and continues once from the restored copy.

It places real paper orders. It never places live orders, never cancels or
closes positions account-wide, and never touches Augr data or host services.

## What is already proven without a broker

| Check | Where |
| --- | --- |
| A restart at each interruption point never posts an order twice and keeps the reservation until the venue settles it | `TestRecoveryDrillOrderInterruptionsNeverDuplicateOrLoseTheOrder` in `internal/cappedbook/recovery_test.go` |
| A sync stopped before or after recording a fill records each fill once after restart | `TestRecoveryDrillFillInterruptionsRecordEachFillOnce` |
| A journal restored from an older copy than the book cannot release an order the venue holds | `TestRecoveryDrillRefusesAJournalOlderThanTheBook` and `TestPaperAbortRequiresTheVenueToReportNoOrder` |
| A journal archive and restore keep the recovery identity | `TestRecoveryIdentitySurvivesJournalArchiveAndRestore` |
| A funded book with a position, a bound exit and an unknown entry survives `pg_dump`/`pg_restore` with the same head, history and retry behaviour | `TestPostgresContractsRecoverySeed` and `TestPostgresContractsRecoveryReplay` through `make test-integration` |

These use fake venues and disposable databases. They prove the logic, not
the venue, the network or the release as deployed.

## Tools

**Interruption points.** `MANTIK_RECOVERY_INTERRUPT=POINT` or
`POINT:buy|sell` makes the process write one JSON line to stderr and exit with
status 86 at that point, without running deferred cleanup. Unset, the points
do nothing. `incubation` refuses an unknown value at startup and prints the
armed point.

| Point | Where the process stops | What recovery must do |
| --- | --- | --- |
| `book-reserved` | The book reserved the order; the adapter has no intent. | Ask the venue, find no order, fence the client ID and release the reservation. |
| `intent-retained` | The adapter retained its intent; the POST was not sent. | Keep the reservation while the outcome is unknown. Once the venue still reports no order two minutes after the intent, record the rejection and release the reservation, without an operator. |
| `order-posted` | The POST was sent; the book has not bound the venue order. | Find the order by its client ID, bind it, import its fills. |
| `order-bound` | The book bound the venue order. | Import its fills and release it. |
| `fills-read` | Sync read venue fills and recorded none of the new ones. | Record each fill once. |
| `fill-recorded` | Sync recorded one new fill and stopped before the rest. | Record the rest once and release the order. |

**Recovery identity.** `mantik incubation --action recovery --id BOOK
--database-env VAR --journal DIR` prints the book's version, state digest,
cash, positions, every reservation with its book and adapter state, the
pending reservations, recorded fill IDs, the journal inventory digest and any
disagreement between the book and the journal. It replays the full book
history and fails if that does not reproduce the stored head. It makes no
broker request and takes the journal lock, so it fails while a supervisor or
run holds the journal. Two identities of the same state are byte-identical.

**Findings** in the identity block a restart until explained:

- `intent_without_reservation`: the journal has an intent the book never
  reserved. The book is older than the journal, so the venue may hold an order
  that no book protects.
- `bound_order_without_intent`: the book bound a venue order the journal has
  no intent for. The journal is older than the book.
- `reservation_without_adapter_record`: expected right after `book-reserved`.
  Otherwise the journal may be older than the book. Sync asks the venue before
  releasing it and fails with `ErrJournalBehindVenue` when the venue has the
  order.
- `intent_differs_from_reservation`: the intent's terms differ from the book.

**Helper.** `scripts/recovery_drill.py` builds probe and protective cycles
and sync inputs from the collector's files, and checks evidence:
`obligations --before A --after B` fails if a reservation, its terms or a
recorded fill disappeared; `venue --identity I --fills F` fails if a venue fill
belongs to no order the book bound, or was not recorded. It makes no network
or database request.

## Before the session (no orders)

Run on the production server as `onnwee`. Confirm that nothing else trades on the paper
account during the drill: no supervisor, analyst or probe run from the #107
runtime (`pgrep -af 'incubation --action'` shows none) and no scheduled task
that would start one.

### 1. Exact release

Use a merged `main` commit that contains the interruption points. Clone it
into a new directory and record its full hash. Use a clone, not a Git worktree:
Go records `vcs.revision` only when `.git` is a directory.

```bash
umask 077
CHECKOUT=/path/to/clean/mantik/checkout   # git status --porcelain is empty
SRC=$(git -C "$CHECKOUT" rev-parse HEAD)
DAY=$(date -u +%Y%m%d)
DRILL="$HOME/.local/state/mantik-recovery-drill-$DAY"
mkdir -m 700 "$DRILL" "$DRILL"/{logs,identity,backup,restore,inputs,rounds}
git -C "$CHECKOUT" archive --format=tar "$SRC" > "$DRILL/source.tar"
(cd "$CHECKOUT" && (umask 022; mise exec -- make verify) && mise exec -- go build -trimpath -o "$DRILL/mantik" ./cmd/mantik)
(cd "$CHECKOUT" && mise exec -- go version -m "$DRILL/mantik") | grep -E 'vcs.revision|vcs.modified' > "$DRILL/mantik.buildinfo"
sha256sum "$DRILL/source.tar" "$DRILL/mantik" > "$DRILL/release.sha256"
(cd "$CHECKOUT" && python3 scripts/release_preflight.py --out-dir "$DRILL/release-preflight")
```

`make verify` runs with umask 022 because several tests write a 0644 file and
expect Mantik to refuse it; under umask 077 the file is private and those tests
fail. A cached earlier pass can hide this.

`mantik.buildinfo` must show `vcs.revision=$SRC` and `vcs.modified=false`.
Pushes to `main` run no CI, so take the CI run of the merged pull request's
head commit: it must be green and its tree must equal `$SRC`'s
(`git rev-parse HEAD^{tree}`). Record its run URL in `$DRILL/timeline.log`.

### 2. Drill files

The quote, bar and calendar inputs come from the #107 runtime's collector,
used read-only for market data and account GETs. It never touches this
drill's database or journal.

`settle` treats every venue fill after `DRILL_START` as the drill's. If
another run uses the paper account on the drill day, such as the #24
observation, set `DRILL_START` again after it has finished flat.

```bash
R107="$HOME/.local/state/mantik-roadmap-overnight-20261116/paper-runtime-20261116T172356Z"
cat > "$DRILL/vars" <<EOF
CHECKOUT=$CHECKOUT
SRC=$SRC
DRILL=$DRILL
R107=$R107
CREDS=$HOME/.local/state/mantik-roadmap-overnight-20261116/paper-preparation-20261116T160607Z/paper-credentials.json
BOOK=drill26-$DAY
GATE=drill26-probe-$DAY
SLEEVE=drill26-probe
DB_CONTAINER=mantik-drill26-$DAY
JOURNAL=$DRILL/paper-journal
DRILL_START=$(date -u +%Y-%m-%dT%H:%M:%SZ)
EOF
printf 'POSTGRES_USER=mantik\nPOSTGRES_PASSWORD=%s\nPOSTGRES_DB=mantik\n' "$(openssl rand -hex 24)" > "$DRILL/postgres.env"
```

Every later step starts with `. "$DRILL/drill.sh"`, which loads the
variables and defines the commands below. `backup` and `restore` stop at their
first failed command. The other commands do not, so check each status, and
treat an empty identity file as a failure. Create the file once:

```bash
cat > "$DRILL/drill.sh" <<'EOF'
umask 077
set -a; . "$DRILL/vars"; [ -f "$DRILL/drill.env" ] && . "$DRILL/drill.env"; set +a
MANTIK="$DRILL/mantik"
HELPER="$CHECKOUT/scripts/recovery_drill.py"
DB=(--database-env MANTIK_DRILL_DATABASE_URL)
broker() { BROKER=(--journal "$JOURNAL" --credentials-file "$CREDS" --account-id "$(cat "$R107/expected-account-id")"); }
note() { echo "$(date -u +%FT%TZ) $*" >> "$DRILL/timeline.log"; }
# supervise [POINT[:SIDE]]: start the supervisor as a user unit.
supervise() {
  broker
  local unit="mantik-$BOOK-supervisor-$(date -u +%H%M%S)"
  systemd-run --user --unit "$unit" -p EnvironmentFile="$DRILL/drill.env" \
    ${1:+--setenv=MANTIK_RECOVERY_INTERRUPT=$1} \
    -p StandardOutput="file:$DRILL/logs/$unit.out" -p StandardError="file:$DRILL/logs/$unit.err" \
    "$MANTIK" incubation --action supervise --id "$BOOK" "${DB[@]}" "${BROKER[@]}" \
    --input "$DRILL/cycle.json" --safety-config "$DRILL/safety-policy.json"
  echo "$unit" > "$DRILL/supervisor.unit"; note "start $unit arm=${1:-none}"
}
supervisor_state() { systemctl --user show -p ActiveState -p ExecMainStatus -p ExecMainPID "$(cat "$DRILL/supervisor.unit")"; }
# wait_exit [SECONDS]: wait (default 90 s) for an armed supervisor to stop; print its status.
wait_exit() { for _ in $(seq "${1:-90}"); do supervisor_state | grep -qE 'ActiveState=(failed|inactive)' && break; sleep 1; done; supervisor_state | tee -a "$DRILL/timeline.log"; }
stop_supervisor() { local u; u=$(cat "$DRILL/supervisor.unit"); systemctl --user stop "$u" || true; supervisor_state >> "$DRILL/timeline.log"; systemctl --user reset-failed "$u" 2>/dev/null || true; note "stopped $u"; }
idle() { echo '{}' > "$DRILL/cycle.json.tmp" && mv "$DRILL/cycle.json.tmp" "$DRILL/cycle.json"; }
identity() { "$MANTIK" incubation --action recovery --id "$BOOK" "${DB[@]}" --journal "$JOURNAL" > "$DRILL/identity/$1.json"; }
probe_cycle() {
  python3 "$HELPER" cycle --quotes "$R107/safety-quotes.json" --out "$DRILL/inputs/$1.json" --id-prefix "drill26-$1" \
    --sleeve "$SLEEVE" --gate "$GATE" --assets AAPL,MSFT --bars "$(jq -r .path "$R107/latest-bars.json")" --calendar "$R107/calendar.json"
  cp "$DRILL/inputs/$1.json" "$DRILL/cycle.json.tmp" && mv "$DRILL/cycle.json.tmp" "$DRILL/cycle.json"; note "staged $1"
}
# stage NAME: wait for the running supervisor's next completed safety cycle, then
# stage a probe cycle. The safety worker writes a book event every interval, and
# a cycle decided before a newer book event is refused ("decision precedes
# retained book state"). The supervisor restamps such a refusal just after the
# retained head and retries (#225), so a refused-then-restamped cycle is not by
# itself a reason to repeat the round; a cycle that still fails is.
stage() {
  local u n0 n; u=$(cat "$DRILL/supervisor.unit")
  n0=$(grep -c book_safety_workers_current "$DRILL/logs/$u.out" || true)
  for _ in $(seq 150); do n=$(grep -c book_safety_workers_current "$DRILL/logs/$u.out" || true); [ "$n" -gt "$n0" ] && break; sleep 0.1; done
  probe_cycle "$1"
}
sync_book() {
  broker
  python3 "$HELPER" sync-input --quotes "$R107/safety-quotes.json" --out "$DRILL/inputs/sync-$1.json"
  "$MANTIK" incubation --action sync --id "$BOOK" "${DB[@]}" "${BROKER[@]}" --input "$DRILL/inputs/sync-$1.json" > "$DRILL/rounds/$1-sync.json"
}
# settle NAME: round-end checks with the supervisor stopped.
settle() {
  broker
  sync_book "$1-end"
  identity "$1-end"
  jq -e '.pending == [] and ([.positions[] | tonumber] | all(. == 0)) and .findings == []' "$DRILL/identity/$1-end.json"
  "$MANTIK" alpaca-paper --action fills --after "$DRILL_START" "${BROKER[@]}" > "$DRILL/rounds/$1-fills.json"
  python3 "$HELPER" venue --identity "$DRILL/identity/$1-end.json" --fills "$DRILL/rounds/$1-fills.json" > "$DRILL/rounds/$1-venue.json"
  echo '{}' > "$DRILL/inputs/flat-account.json"
  "$MANTIK" alpaca-paper --action reconcile --input "$DRILL/inputs/flat-account.json" "${BROKER[@]}" > "$DRILL/rounds/$1-reconcile.json"
  jq -e 'length == 0' "$DRILL/rounds/$1-reconcile.json"
  note "settled $1"
}
# replay_cycle NAME: run a recovered round's original cycle once more; it must place nothing.
replay_cycle() {
  broker
  "$MANTIK" incubation --action run --id "$BOOK" "${DB[@]}" "${BROKER[@]}" --input "$DRILL/inputs/$1.json" > "$DRILL/rounds/$1-replay.json" 2> "$DRILL/rounds/$1-replay.err" || true
  "$MANTIK" alpaca-paper --action fills --after "$DRILL_START" "${BROKER[@]}" > "$DRILL/rounds/$1-replay-fills.json"
  cmp <(jq -S . "$DRILL/rounds/$1-fills.json") <(jq -S . "$DRILL/rounds/$1-replay-fills.json") && note "replay of $1 placed nothing"
}
# backup NAME: a coherent pair, taken with every writer stopped.
backup() (
  set -e
  mkdir "$DRILL/backup/$1"
  identity "$1-before"
  docker exec "$DB_CONTAINER" pg_dump -U mantik -d mantik -Fc > "$DRILL/backup/$1/db.dump"
  "$MANTIK" alpaca-archive --journal "$JOURNAL" --destination "$DRILL/backup/$1/journal" > "$DRILL/backup/$1/archive-receipt.json"
  identity "$1-after"
  [ -s "$DRILL/identity/$1-before.json" ]
  cmp "$DRILL/identity/$1-before.json" "$DRILL/identity/$1-after.json"
  sha256sum "$DRILL/backup/$1/db.dump" > "$DRILL/backup/$1/db.dump.sha256"; note "backup $1"
)
# restore NAME [keep]: restore into a new container and journal, then compare.
restore() (
  set -e
  local c="mantik-$BOOK-restore-$1" dir="$DRILL/restore/$1" port url
  mkdir "$dir"
  if [ -n "${2:-}" ]; then
    docker run -d --name "$c" --label mantik.drill="$BOOK" --env-file "$DRILL/postgres.env" \
      -v "$c:/var/lib/postgresql/data" -p 127.0.0.1::5432 postgres:17 > "$dir/container-id"
  else
    docker run -d --name "$c" --label mantik.drill="$BOOK" --env-file "$DRILL/postgres.env" \
      -p 127.0.0.1::5432 postgres:17 > "$dir/container-id"
  fi
  for _ in $(seq 60); do docker exec "$c" pg_isready -h 127.0.0.1 -U mantik -d mantik >/dev/null 2>&1 && break; sleep 1; done
  docker exec -i "$c" pg_restore -U mantik -d mantik --exit-on-error < "$DRILL/backup/$1/db.dump"
  "$MANTIK" alpaca-restore --archive "$DRILL/backup/$1/journal" --sha256 "$(jq -r .sha256 "$DRILL/backup/$1/archive-receipt.json")" \
    --destination "$dir/journal" > "$dir/restore-receipt.json"
  port=$(docker port "$c" 5432/tcp | sed 's/.*://')
  url=$(sed -E "s#@127\.0\.0\.1:[0-9]+/#@127.0.0.1:$port/#" <<<"$MANTIK_DRILL_DATABASE_URL")
  echo "MANTIK_DRILL_DATABASE_URL=$url" > "$dir/drill.env"
  MANTIK_DRILL_DATABASE_URL="$url" "$MANTIK" incubation --action recovery --id "$BOOK" "${DB[@]}" --journal "$dir/journal" > "$DRILL/identity/$1-restored.json"
  [ -s "$DRILL/identity/$1-restored.json" ]
  cmp "$DRILL/identity/$1-after.json" "$DRILL/identity/$1-restored.json"; note "restore $1 identity equal"
  [ -n "${2:-}" ] || { docker rm -f "$c" >/dev/null; note "removed $c"; }
)
EOF
```

The restored copies in rounds 0 and 2 are compared and then removed; their
dumps and archives stay. They never receive credentials.

### 3. Database, book, gate and safety policy

```bash
. "$DRILL/drill.sh"
docker run -d --name "$DB_CONTAINER" --label mantik.drill="$BOOK" --env-file "$DRILL/postgres.env" \
  -v "$DB_CONTAINER:/var/lib/postgresql/data" -p 127.0.0.1::5432 postgres:17 > "$DRILL/container-id"
for _ in $(seq 60); do docker exec "$DB_CONTAINER" pg_isready -h 127.0.0.1 -U mantik -d mantik >/dev/null 2>&1 && break; sleep 1; done
PORT=$(docker port "$DB_CONTAINER" 5432/tcp | sed 's/.*://')
PW=$(sed -n 's/^POSTGRES_PASSWORD=//p' "$DRILL/postgres.env")
echo "MANTIK_DRILL_DATABASE_URL=postgres://mantik:$PW@127.0.0.1:$PORT/mantik?sslmode=disable" > "$DRILL/drill.env"
unset PW
. "$DRILL/drill.sh"

jq -n --arg id "$BOOK" --arg account "$(cat "$R107/expected-account-id")" --arg at "$(date -u +%FT%TZ)" \
  '{Config: {ID: $id, BrokerAccountID: $account, Type: "cash", OpenedAt: $at, OpeningCash: "2000", DepositAmount: "500", EveryWeeks: 2}}' > "$DRILL/inputs/book-init.json"
"$MANTIK" incubation --action init --id "$BOOK" "${DB[@]}" --input "$DRILL/inputs/book-init.json" > "$DRILL/book-init.json"
docker exec "$DB_CONTAINER" psql -U mantik -d mantik -Atc 'SELECT max(version) FROM mantik_schema' > "$DRILL/schema-version"

jq --arg id "$GATE" '.ID = $id' "$HOME/.local/state/mantik-probe-20261201/probe-gate-declaration.json" > "$DRILL/inputs/gate.json"
"$MANTIK" strategy-gate --action declare --id "$GATE" "${DB[@]}" --input "$DRILL/inputs/gate.json" > "$DRILL/gate-declared.json"
"$MANTIK" strategy-gate --action evaluate --id "$GATE" "${DB[@]}" > "$DRILL/gate-evaluated.json"
jq -e '.Decision.Status == "probe"' "$DRILL/gate-evaluated.json"

jq -n --arg quotes "$R107/safety-quotes.json" '{QuotesFile: $quotes, Symbols: ["AAPL","MSFT","SPY"],
  Fees: {AAPL: "0.05", MSFT: "0.05", SPY: "0.05"}, MaximumHoldingSeconds: 120, IntervalSeconds: 5}' > "$DRILL/safety-policy.json"
idle
```

The probe holds AAPL and MSFT at equal weight in a sleeve capped at 1% of
book equity, about $20 in total. The safety supervisor closes each position
120 seconds after it opens.

### 4. Account baseline and round 0

Run the collector's account preflight and the first backup pair. The
collector's `preflight` writes the bars and calendar the probe cycles use. It
needs the previous session's completed bars, so run it on the drill day
before the close; after the close it refuses until the next UTC day.
The GET-only `fills` read creates the drill's journal, with its manifest and
account check; `recovery` and `alpaca-archive` refuse a journal that does not
exist yet. `verify-account` compares the account's positions and open orders with the
capture taken when the #107 runtime was prepared, which held no positions
and no open orders (checked 2026-12-06). It must match before round 1 and
after the last round.

```bash
. "$DRILL/drill.sh"
python3 "$R107/collector.py" preflight
python3 "$R107/collector.py" verify-account
jq -e '.positions_equal_original and .orders_equal_original' "$R107/account-preservation-check.json"
broker; "$MANTIK" alpaca-paper --action fills --after "$DRILL_START" "${BROKER[@]}" > "$DRILL/rounds/r0-fills.json"
identity r0-start
backup r0
restore r0
```

## During the regular session

Start the quote collector for the session; each run lasts at most an hour,
so start a new unit when one ends. Every probe cycle and sync needs quotes no
older than 60 seconds.

```bash
. "$DRILL/drill.sh"
systemd-run --user --unit "mantik-$BOOK-quotes-$(date -u +%H%M)" \
  -p StandardOutput="file:$DRILL/logs/quotes-$(date -u +%H%M).out" python3 "$R107/collector.py" quotes --count 1800
```

Each round starts flat with the supervisor stopped and ends with `settle`.
Before every restart after an interruption, run `idle` so the restarted
supervisor does not pick up the old cycle again; `replay_cycle` then checks
that cycle on purpose. Record every exit status. An armed run must end with
`ExecMainStatus=86`, and its `.err` log must hold one line such as
`{"recovery_interrupt":"order-posted","side":"buy","client_order_id":"sized-…"}`.
If the point did not fire, record that and repeat the round with a new cycle.

### Round 1: entry intent, no POST (unknown outcome)

```bash
. "$DRILL/drill.sh"
supervise intent-retained:buy; sleep 15; stage r1; wait_exit
identity r1-interrupted
jq -e '.pending | length == 1' "$DRILL/identity/r1-interrupted.json"
jq '.orders[] | select(.book == "reserved") | {client_order_id, adapter}' "$DRILL/identity/r1-interrupted.json"   # adapter "intent"
idle; supervise; sleep 60; stop_supervisor        # within two minutes of the interruption: safety cycles report the unresolved submission; nothing is posted
```

At least two minutes after the interruption, recover without an operator
command:

```bash
. "$DRILL/drill.sh"
supervise; sleep 30; stop_supervisor
identity r1-recovered
python3 "$HELPER" obligations --before "$DRILL/identity/r1-interrupted.json" --after "$DRILL/identity/r1-recovered.json"
settle r1; replay_cycle r1
```

Pass: with no `resolve-absent`, the order ends `rejected` with adapter
`rejected`, no venue fill exists for it, and the account is flat.

### Round 2: entry POST sent, not acknowledged; backup with the order pending

```bash
. "$DRILL/drill.sh"
supervise order-posted:buy; sleep 15; stage r2; wait_exit
identity r2-interrupted        # one pending order: book "reserved", no venue_order_id, adapter "intent"
backup r2; restore r2
sleep 120                      # let the holding limit pass while no supervisor runs
idle; supervise; sleep 90; stop_supervisor
identity r2-recovered
python3 "$HELPER" obligations --before "$DRILL/identity/r2-interrupted.json" --after "$DRILL/identity/r2-recovered.json"
settle r2; replay_cycle r2
```

Pass: the restored identity equals the backup identity; after restart the
order is bound, its fill recorded once, a protective sell opened and filled,
and the book is flat. Record the time from the holding deadline to the exit
fill from the supervisor log.

### Round 3: entry acknowledged; fill read but not recorded, then partly recorded

```bash
. "$DRILL/drill.sh"; broker
supervise order-bound:buy; sleep 15; stage r3; wait_exit
identity r3-interrupted        # book "bound"
sleep 10                       # let the venue fill the order
MANTIK_RECOVERY_INTERRUPT=fills-read sync_book r3-a; echo "exit $?"        # 86; no fill recorded
identity r3-fills-read
MANTIK_RECOVERY_INTERRUPT=fill-recorded sync_book r3-b; echo "exit $?"     # 86; one fill recorded, not released
identity r3-fill-recorded
idle; supervise; sleep 150; stop_supervisor
identity r3-recovered
python3 "$HELPER" obligations --before "$DRILL/identity/r3-fill-recorded.json" --after "$DRILL/identity/r3-recovered.json"
settle r3; replay_cycle r3
```

Both armed syncs must exit with status 86. If the order had not filled yet,
`fills-read` does not fire and the sync exits 0 having recorded nothing: wait
and repeat that line.

### Round 4: protective exit intent, no POST (pending protection, unknown outcome)

```bash
. "$DRILL/drill.sh"
supervise intent-retained:sell; sleep 15; stage r4
wait_exit 300                  # the entry fills; at the holding limit the protective sell stops before its POST
identity r4-interrupted        # a position, and a pending sell with adapter "intent"
idle; supervise; sleep 240; stop_supervisor   # for two minutes sync reports the unresolved exit; then it rejects it and a new exit closes the position
identity r4-recovered
python3 "$HELPER" obligations --before "$DRILL/identity/r4-interrupted.json" --after "$DRILL/identity/r4-recovered.json"
settle r4; replay_cycle r4
```

Pass: with no `resolve-absent`, the stuck exit is rejected and never reached
the venue; a new exit with a new client ID closes the position; one sell per
position appears in the fills. Record the unprotected interval: from the
interruption to the new exit's fill. Expect a little over two minutes (see
residual risks).

### Round 5: protective exit POST sent, not acknowledged

```bash
. "$DRILL/drill.sh"
supervise order-posted:sell; sleep 15; stage r5; wait_exit 300
identity r5-interrupted        # a position and an unbound pending sell
idle; supervise; sleep 60; stop_supervisor
identity r5-recovered
python3 "$HELPER" obligations --before "$DRILL/identity/r5-interrupted.json" --after "$DRILL/identity/r5-recovered.json"
settle r5; replay_cycle r5
```

Pass: the posted exit is bound and its fill recorded once; no second exit
was sent.

### Round 6: quote feed lost while exposed

```bash
. "$DRILL/drill.sh"
supervise; sleep 15; stage r6; sleep 20
systemctl --user stop $(systemctl --user list-units --plain --no-legend "mantik-$BOOK-quotes-*" | awk '{print $1}')
note "quotes stopped"; sleep 180                    # holding limit passes with stale quotes; no exit can be priced
systemd-run --user --unit "mantik-$BOOK-quotes-$(date -u +%H%M)" \
  -p StandardOutput="file:$DRILL/logs/quotes-$(date -u +%H%M).out" python3 "$R107/collector.py" quotes --count 1800
note "quotes restarted"; sleep 60; stop_supervisor
identity r6-end-pre; settle r6
```

Pass: the supervisor log shows failed safety cycles while quotes were stale
and no order priced from them; after the feed returned, the exit filled.

### Round 7: entry before adapter intent

```bash
. "$DRILL/drill.sh"
supervise book-reserved:buy; sleep 15; stage r7; wait_exit
identity r7-interrupted        # finding reservation_without_adapter_record; adapter "none"
idle; supervise; sleep 30; stop_supervisor
identity r7-recovered
python3 "$HELPER" obligations --before "$DRILL/identity/r7-interrupted.json" --after "$DRILL/identity/r7-recovered.json"
settle r7; replay_cycle r7
```

Pass: sync asked the venue, found no order, fenced the client ID
(adapter `aborted`) and rejected the reservation. No venue order exists for it.

### Round 8: continue from a restored copy with an order pending

This round makes the restored pair the canonical book. The original
container is stopped and kept, and never started again.

```bash
. "$DRILL/drill.sh"
supervise order-posted:buy; sleep 15; stage r8; wait_exit
identity r8-interrupted
backup r8; restore r8 keep
docker stop "$DB_CONTAINER"; note "retired $DB_CONTAINER"
sed -i -e "s#^DB_CONTAINER=.*#DB_CONTAINER=mantik-$BOOK-restore-r8#" -e "s#^JOURNAL=.*#JOURNAL=$DRILL/restore/r8/journal#" "$DRILL/vars"
cp "$DRILL/restore/r8/drill.env" "$DRILL/drill.env"
. "$DRILL/drill.sh"
identity r8-restored-start
cmp "$DRILL/identity/r8-interrupted.json" "$DRILL/identity/r8-restored-start.json"
sleep 120; idle; supervise; sleep 90; stop_supervisor
identity r8-recovered
python3 "$HELPER" obligations --before "$DRILL/identity/r8-interrupted.json" --after "$DRILL/identity/r8-recovered.json"
settle r8; replay_cycle r8
```

Pass: the restored pair binds the posted order, records its fill once,
closes it through protection, and reconciles flat with the account.

## Pass criteria

The drill passes only if all of these hold. Stop at the first failure (see
"If a check fails").

1. Every armed run exited with status 86 at the armed point and side.
2. After each interruption, the identity shows the state in the point table,
   with no finding other than the expected one after `book-reserved`.
3. Every `obligations` check passes: no reservation, term or recorded fill
   disappeared, and the book version never went back.
4. Every `settle` passes: the book has no pending reservation, every position
   is zero, there are no findings, every venue fill since `DRILL_START`
   belongs to an order the book bound and is recorded, and the whole-account
   reconciliation returns no difference.
5. Every `replay_cycle` places nothing.
6. Every backup's before and after identities are equal, and each restored
   identity equals the backup identity.
7. The collector's final `verify-account` shows positions and open orders
   equal to the empty baseline.

Report separately, not as pass or fail: the protection gap in rounds 2, 4,
5, 6 and 8, the time each recovery took, and any refusal you did not expect.

## Evidence

Keep everything under `$DRILL` (mode 0700), outside Git: `source.tar`,
`release.sha256`, `mantik.buildinfo`, the release preflight receipt, the CI
run URL, `schema-version`, every identity, cycle and sync input, supervisor
and collector logs with unit names and exit statuses, `timeline.log`,
fills and reconciliation outputs, helper reports, dumps with their SHA-256,
journal archives with their receipts, and restore receipts. The #107
collector keeps its own raw GET receipts in its runtime directory. Finish
with:

```bash
. "$DRILL/drill.sh"
(cd "$DRILL" && find . -type f ! -name SHA256SUMS -print0 | sort -z | xargs -0 sha256sum > SHA256SUMS)
```

Post a summary to #26 with the source commit, binary SHA-256, round
results, protection gaps and residual risks. Do not post account IDs,
credentials, database URLs or raw provider bodies.

## If a check fails

Stop the supervisor. Do not start another round. Keep the failing state:
take an identity and a backup pair before changing anything.

If the book still holds a position, close only this book's positions with a
protective cycle:

```bash
. "$DRILL/drill.sh"; broker
python3 "$HELPER" cycle --quotes "$R107/safety-quotes.json" --out "$DRILL/inputs/flat.json" --id-prefix drill26-flat --protective
"$MANTIK" incubation --action run --id "$BOOK" "${DB[@]}" "${BROKER[@]}" --input "$DRILL/inputs/flat.json"
```

Cancel only this book's own open orders, one client ID at a time:
`"$MANTIK" alpaca-paper --action cancel --client-order-id ID "${BROKER[@]}"`.
Never cancel all orders or close all positions on the account. Read an order
again after cancelling; a cancel request is not a cancellation.

## Cleanup

With the book flat and `settle` passed:

```bash
. "$DRILL/drill.sh"
stop_supervisor
systemctl --user stop $(systemctl --user list-units --plain --no-legend "mantik-$BOOK-*" | awk '{print $1}') 2>/dev/null || true
docker stop "$DB_CONTAINER"
docker ps -a --filter label=mantik.drill="$BOOK" --format '{{.Names}} {{.Status}}' >> "$DRILL/timeline.log"
```

Stop only units and containers named for this drill. Keep the stopped
database containers and their volumes, the dumps and the archives. Leave the
#107 runtime, its book and its collector state as they were.

## Residual risks

- **A submission stopped between its intent and its POST leaves its book
  without working exits for a little over two minutes.** Sync cannot tell a
  POST that never left from one the venue has not shown yet, so it keeps the
  reservation until the venue still reports no order two minutes after the
  intent (decision 30). Then it records the rejection and the safety worker
  routes new exits. While a submission is unresolved, every safety cycle for
  the book fails, so the book's other positions wait too. Round 4 measures
  this. On 2026-12-07, under the earlier rule (an operator's `resolve-absent`
  on a ten-minute-old intent), it measured 626 and 628 seconds, and the MSFT
  position, which had no stuck order, waited as long as AAPL. If the venue
  ever accepted a POST but hid it for more than two minutes, the new exit
  would be a second sell for the same shares; a fill from the hidden order
  would show up in the venue check as an unowned fill.
- **A cycle and the safety worker take turns on one paper client**
  ([#217](https://github.com/subculture-collective/mantik/issues/217)). Before
  the fix, overlapping calls failed the safety cycle with "alpaca request
  already in flight" and admission refused the cycle's entries; on 2026-12-07
  this refused six probe cycles in a row and stopped round 8. Now a cycle that
  starts during a safety cycle waits for it, and a protective exit can wait for
  one running cycle.
- The book and its journal must be backed up together, with every writer
  stopped. A journal restored from an older copy than the book now fails
  closed (`ErrJournalBehindVenue`); a book restored from an older copy than
  the journal shows up only as `intent_without_reservation`, and the venue may
  then hold a position no book protects. Never restore one without the other.
- Alpaca refuses a second order with the same client ID, so a retry under the
  original ID cannot duplicate an order. The risk this drill checks is a new
  client ID for an obligation that was already met, which the venue check
  catches as an unowned or extra fill.
- The drill covers stock day-limit orders on one paper book. Multi-leg option
  journals, owner-receipt funding and the analyst path are outside it.
- A pass shows recovery for the states the drill reached. It says nothing
  about strategy quality or profitability and earns no qualification credit.
