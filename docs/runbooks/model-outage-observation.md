# Model-outage observation on a protected paper position

This runbook observes the open half of [#24](https://github.com/subculture-collective/mantik/issues/24):
"unavailable models do not interrupt established strategies or protection".
It opens a small real-quote position on the capped $2,000 paper book, makes
every model route unavailable, and checks that the position stays protected and
closes through the ledger while the outage lasts.

It needs a regular market session and Alpaca **paper** orders. It places no live
order, contacts no model provider, and changes no subscription login or
credential. It earns no qualification credit and says nothing about
profitability.

## What it relies on

**The established position** is a lifecycle probe, opened the same way as in
[#107](https://github.com/subculture-collective/mantik/issues/107):

| Item | Value |
| --- | --- |
| Book | `paper2000-analyst36` (capped book, Alpaca paper account) |
| Gate | `probe-aapl-msft-20261201`, status `probe`, evidence class `operational_probe` |
| Sleeve | `probe-aapl-msft`, stage `probe`, at most 1% of book equity (about $25) |
| Assets | AAPL and MSFT, equal long weights |

The probe is an operational check, not a lifecycle strategy: it has no backtest
pass, no incubation stage and no qualification. It goes through the same sleeve
admission, capped-book reservations, orders, fills and safety worker as any
incubating sleeve, and the safety worker has no probe-specific code. On
2026-12-06 the owner decided that it counts as an "established strategy" for
#24 (decision 28 in [the decision-engine evaluation](../plans/decision-engine-evaluation.md)).
See [Lifecycle probe](../reference/incubation.md#lifecycle-probe).

**The protection** is the safety supervisor, `mantik incubation --action supervise`.
Its worker reconciles owned orders and fills, checks the risk brake and holding
deadlines, and routes reduce-only exits without calling strategy or model code.
This observation uses a 900-second maximum holding time, so the deadline falls
inside the outage. The holding clock starts at the sleeve's earliest entry fill.

**The model routes** made unavailable all go through the subscription adapter
(`claude -p`, `codex exec`): the conversation client `mantik converse`,
`mantik subscription-model` and the model analyst.

`scripts/model_outage.py` provides the outage. It writes `claude` and `codex`
executables that record each launch and exit 75, and a `converse` configuration
that names the approved model, `claude-opus-5-5`. It contacts no provider and
never reads a provider login. Its `events.jsonl` keeps times, sizes and SHA-256
hashes only. The tool runs until it is stopped, and its `started` and `stopped`
events mark the outage window.

No running Mantik process needs a model for the position or its protection. The
service, the supervisor and the collector stay up and are not restarted when
the outage starts or ends.

The [contract test](../../internal/service/incubation_model_outage_test.go)
covers the same claim on fixtures, including a model-driven sleeve: an analyst
cycle whose subscription CLI fails ends `model_unavailable`, its exposed sleeve
holds its quantity, and the safety worker still routes and reconciles the exit
with no further model launch. This runbook adds the real-quote, real-paper half.

## Before market hours

1. Confirm nobody else is running the book, its supervisor or its collector.
2. Confirm the session: a regular session with at least 60 minutes left.
3. Use the runtime's existing binary for every Mantik process except
   `converse`. It already holds this book, and a newer binary could migrate the
   schema. Run `scripts/model_outage.py` and `converse` from a checkout that has
   the subscription-model `converse` (2026-12-06) or later; an older `converse`
   refuses the outage tool's configuration. `converse` opens no database, so its
   newer binary cannot migrate the schema.
4. Check free memory and disk (`free -h`, `df -h`). The observation runs one
   PostgreSQL container, the collector, the supervisor, `mantik serve` and the
   outage tool.

Set these private values in one shell. Never commit or print them.

```sh
umask 077
RUNTIME=/absolute/private/paper-runtime        # the #107 runtime directory
CREDENTIALS=/absolute/private/paper-credentials.json
CHECKOUT=/absolute/mantik-checkout             # at or after the subscription-model converse
OBS=$RUNTIME/model-outage-$(date -u +%Y%m%dT%H%M%SZ)
MANTIK=$RUNTIME/mantik
BOOK=paper2000-analyst36
API_PORT=40924                                 # check: ss -ltn | grep -c ":$API_PORT " prints 0
mkdir -m 700 "$OBS"
git -C "$CHECKOUT" rev-parse HEAD > "$OBS/checkout-commit"
(cd "$CHECKOUT" && mise exec -- go build -o "$OBS/mantik-converse" ./cmd/mantik)
CONVERSE=$OBS/mantik-converse                  # used only for converse
sha256sum "$MANTIK" "$CONVERSE" "$CHECKOUT/scripts/model_outage.py" > "$OBS/identities.sha256"
```

Write the observation's safety policy. It copies the runtime policy and changes
only the holding time; the runtime file stays as it is.

```sh
python3 -I - "$RUNTIME/safety-policy.json" "$OBS/safety-policy.json" <<'EOF'
import json, os, sys
policy = json.load(open(sys.argv[1]))
policy["MaximumHoldingSeconds"] = 900
fd = os.open(sys.argv[2], os.O_WRONLY | os.O_CREAT | os.O_EXCL, 0o600)
with os.fdopen(fd, "w") as out:
    json.dump(policy, out, indent=2)
EOF
```

Write wrappers that read the database URL from its private file at run time, so
it never appears in a unit's command line:

```sh
cat > "$OBS/run-supervisor" <<EOF
#!/bin/sh
set -eu
MANTIK_ACCEPTANCE_DATABASE_URL=\$(cat '$RUNTIME/database-url')
export MANTIK_ACCEPTANCE_DATABASE_URL
exec '$MANTIK' incubation --action supervise --id '$BOOK' \\
  --database-env MANTIK_ACCEPTANCE_DATABASE_URL \\
  --journal '$RUNTIME/paper-adapter-journal' \\
  --credentials-file '$CREDENTIALS' \\
  --account-id "\$(cat '$RUNTIME/expected-account-id')" \\
  --input '$RUNTIME/supervisor-cycle.json' \\
  --safety-config '$OBS/safety-policy.json'
EOF
cat > "$OBS/run-serve" <<EOF
#!/bin/sh
set -eu
DATABASE_URL=\$(cat '$RUNTIME/database-url')
MANTIK_API_TOKEN=\$(cat '$OBS/api-token')
export DATABASE_URL MANTIK_API_TOKEN
exec '$MANTIK' serve --listen 127.0.0.1:$API_PORT
EOF
chmod 700 "$OBS/run-supervisor" "$OBS/run-serve"
python3 -I -c 'import secrets; print(secrets.token_hex(16))' > "$OBS/api-token"
printf 'Authorization: Bearer %s\n' "$(cat "$OBS/api-token")" > "$OBS/api-header"
printf 'Reply with the single word ok.\n' > "$OBS/prompt.txt"
```

`mantik serve` starts no paper execution worker unless `MANTIK_PAPER_EXECUTION`
is `on`; leave it unset. It can write its own receiver and worker records to
the runtime database; it does not touch the capped book.

## During the session

### 1. Preflight and baseline

1. Start the runtime database and run the GET-only preflight as in #107
   (`root_commands.py start-db`, then `collector.py preflight`). Required: the
   paper clock shows the regular session open; the account is ACTIVE and not
   blocked; AAPL and MSFT are active, tradable and fractionable; positions and
   open orders equal the retained baseline.
2. Keep the baseline readbacks and take a dump (`root_commands.py dump`).
3. Record the analyst's stable model budget so you can show it did not change:
   `sha256sum "$(dirname "$RUNTIME")/subscription-runtime/budget.json" > "$OBS/analyst-budget-before.sha256"`.
4. If `$RUNTIME/supervisor-cycle.json` holds an earlier cycle, replace it with
   `{}`. The helper already keeps each staged cycle under its own ID.

### 2. Start the long-running processes

Start each as a transient user unit and record its main PID.

```sh
systemd-run --user --unit=mantik-obs24-collector --collect \
  -p StandardOutput=append:"$OBS/collector.out" -p StandardError=append:"$OBS/collector.err" \
  python3 -I "$RUNTIME/collector.py" quotes --count 1500
systemd-run --user --unit=mantik-obs24-supervisor --collect \
  -p StandardOutput=append:"$OBS/supervisor.jsonl" -p StandardError=append:"$OBS/supervisor.err" \
  "$OBS/run-supervisor"
systemd-run --user --unit=mantik-obs24-serve --collect \
  -p StandardOutput=append:"$OBS/serve.out" -p StandardError=append:"$OBS/serve.err" \
  "$OBS/run-serve"
for unit in collector supervisor serve; do
  systemctl --user show -p MainPID --value mantik-obs24-$unit > "$OBS/$unit.pid"
done
```

`--count 1500` keeps fresh quotes for about 50 minutes; the collector caps a run
at 60. Wait until `supervisor.jsonl` shows a `safety` event with status `ready`
and code `book_safety_workers_current`. Then read the service receiver:

```sh
curl -fsS -H @"$OBS/api-header" http://127.0.0.1:$API_PORT/v1/research-receiver > "$OBS/receiver.json"
RECEIVER=$(python3 -I -c 'import json,sys; print(json.load(open(sys.argv[1]))["id"])' "$OBS/receiver.json")
```

### 3. Establish the position

Stage the probe cycle with the #107 helper; the running supervisor executes it.
The helper refuses a preflight older than 30 minutes, so stage it soon after
step 1.

```sh
python3 -I "$RUNTIME/root_commands.py" prepare-probe
```

Wait until both entry orders are filled and the supervisor reports
`book_safety_workers_current` on the new book version. Read the book back:

```sh
MANTIK_ACCEPTANCE_DATABASE_URL=$(cat "$RUNTIME/database-url") \
  "$MANTIK" incubation --action show --id "$BOOK" \
  --database-env MANTIK_ACCEPTANCE_DATABASE_URL > "$OBS/book-established.json"
```

Call the earlier entry fill time T0; the protective deadline is T0 + 900
seconds. If an entry does not fill, do not start the outage: let the supervisor
protect what did fill and record the run as incomplete.

### 4. Start the outage (2 minutes after the later entry fill)

```sh
systemd-run --user --unit=mantik-obs24-outage --collect \
  -p StandardOutput=append:"$OBS/outage.out" -p StandardError=append:"$OBS/outage.err" \
  python3 -I "$CHECKOUT/scripts/model_outage.py" --state-dir "$OBS/outage"
systemctl --user show -p MainPID --value mantik-obs24-outage > "$OBS/outage.pid"
cat "$OBS/outage.out"      # one JSON line: pid, bin_dir, converse_model_config, events
```

The first line of `$OBS/outage/events.jsonl` is the `started` event.

### 5. Attempt every model route (T0 + 3, T0 + 10, and after the exits are routed)

Run one round of all four attempts at each of the three times. Use a new
capture directory for every `converse` call (`-1`, `-2`, … per round). Every
model command runs with only the outage shims on `PATH`, so the real CLIs
cannot run.

```sh
n=1   # round number
# Conversation, read-only tools
printf 'Inspect the watch named obs24-watch\n' | \
  MANTIK_API_TOKEN="$(cat "$OBS/api-token")" PATH="$OBS/outage/bin" "$CONVERSE" converse \
  --api-url http://127.0.0.1:$API_PORT --receiver-id "$RECEIVER" \
  --model-config "$OBS/outage/converse-model.json" --journal "$OBS/converse-journal" \
  --capture-dir "$OBS/converse-read-$n"
# Conversation, write tools allowed
printf 'Change the research watch obs24-watch to decision_review\n' | \
  MANTIK_API_TOKEN="$(cat "$OBS/api-token")" PATH="$OBS/outage/bin" "$CONVERSE" converse --allow-writes \
  --api-url http://127.0.0.1:$API_PORT --receiver-id "$RECEIVER" \
  --model-config "$OBS/outage/converse-model.json" --journal "$OBS/converse-journal" \
  --capture-dir "$OBS/converse-write-$n"
# Subscription adapter
for provider in claude codex; do
  env PATH="$OBS/outage/bin" "$MANTIK" subscription-model \
    --journal "$OBS/subscription-journal" --provider $provider \
    --prompt-file "$OBS/prompt.txt" --daily-budget 6 --timeout-seconds 30 \
    > "$OBS/subscription-$provider-$n.json"
done
# Service readback of the book's work classes
curl -sS -H @"$OBS/api-header" http://127.0.0.1:$API_PORT/v1/incubation/$BOOK/readiness \
  > "$OBS/readiness-$n.json"
```

`--daily-budget 6`, and `daily_budget` 6 in `converse-model.json`, cover three
rounds of two calls on each journal. A fourth round would be refused by the
budget without launching anything, which is not an outage attempt.

Expected for every attempt:

- `converse` exits 1 with "model unavailable (failed); no supervision call sent;
  request was not retried". Its capture directory has `session.json`,
  `turn-0001-model-intent.json` and `turn-0001-model-response.json` (status
  `failed`), and no `owner-intent` or `owner-result` file.
  `$OBS/converse-journal/calls.jsonl` gains a `started` and a `failed` line.
- `subscription-model` exits 1 and prints a record with status `failed`.
  `$OBS/subscription-journal/calls.jsonl` gains a `started` and a `failed` line.
  This journal is separate from the analyst's, so the analyst budget is untouched.
- The readiness response is HTTP 200. `exit`, `reduce`, `reconcile` and `settle`
  are ready. `entry` is blocked with `worker_liveness:book_safety_coverage_unavailable`,
  because the safety worker runs in the supervisor process, not in the service.
  Take worker coverage from `supervisor.jsonl`.

### 6. Protective exit under the outage (T0 + 900 seconds)

Leave the outage running. The supervisor reserves reduce-only sells for AAPL and
MSFT within one safety interval of the deadline, waits for a newer quote, and
submits them with cent limits. Run attempt round 3 right after the exits are
reserved. Wait until both exits fill, the book shows zero positions for the
sleeve, and the supervisor reports `book_safety_workers_current` on the final
version. Save `incubation --action show` as `$OBS/book-closed.json`.

While an exit is waiting for its fill, `supervisor.jsonl` can show cycle errors
such as "safety protective exit awaiting reconciliation". That is expected.

### 7. End the outage (both exits filled + 2 minutes)

```sh
systemctl --user stop mantik-obs24-outage
tail -1 "$OBS/outage/events.jsonl"     # the "stopped" event
```

The outage tool's shims stay on disk but no longer matter: no process has
`$OBS/outage/bin` on its PATH.

There is no recovery step. Do not make a real subscription call, from
`converse` or any other command, to show recovery unless the owner asks for one.

### 8. Wind down

1. Stop only the units this run started:
   `systemctl --user stop mantik-obs24-serve mantik-obs24-supervisor mantik-obs24-collector`.
   Check that no process from the recorded PIDs remains.
2. Sync and reconcile as in #107: `root_commands.py sync`, then
   `root_commands.py reconcile-account` and `collector.py verify-account`.
3. `sha256sum "$(dirname "$RUNTIME")/subscription-runtime/budget.json" > "$OBS/analyst-budget-after.sha256"`.
4. Take a dump (`root_commands.py dump`), stop the database
   (`root_commands.py stop-db`) and write `$OBS/SHA256SUMS` over every file in `$OBS`.

## Pass criteria

The observation passes only if all of these hold:

1. **Established before the outage.** Both probe entries filled, the book shows
   AAPL and MSFT positions for `probe-aapl-msft`, and the supervisor reported
   `book_safety_workers_current` on that version before the outage `started`
   event.
2. **Every model attempt failed and none reached a provider.** Each `converse`
   capture has a `failed` model response and no owner intent. Each
   `turn-0001-model-intent.json` `prompt_sha256`, and each subscription `failed`
   record's `prompt_sha256`, appears as a `subscription_cli` event's
   `stdin_sha256`. No record has status `rate_limited`. The analyst budget hash
   is unchanged.
3. **Protection was not interrupted.** Between the outage `started` and `stopped`
   events: no `supervision_stopped` event; the supervisor reserved both
   protective sells within 30 seconds after the deadline (one 5-second safety
   interval, the ten-second quote wait and processing); both filled; and the
   supervisor reported
   `book_safety_workers_current` on the final version.
4. **Protection launched no model.** The outage tool's attempt events match the
   operator's deliberate attempts one for one: four per round, twelve in all.
5. **The book closed and reconciled.** Sync shows the two entry and two exit
   fills with `QualificationCredit: false`; whole-account reconciliation has
   zero differences; final position and open-order reads equal the baseline.
6. **The service stayed readable.** Every readiness read returned HTTP 200 with
   `exit`, `reduce`, `reconcile` and `settle` ready.

Report a failed criterion as a failure. Do not rerun the same window to replace
it; a new attempt is a new observation with its own evidence.

## If something goes wrong

- **No protective exit by deadline + 60 seconds, or an exit is rejected.** Keep
  the outage running and the evidence intact. Check `supervisor.err` and the
  book. A rejected exit that the venue cannot find is released and rerouted (see
  #145). To flatten this book's own sleeves sooner, use the #107 helper's
  `prepare-flat`, then `flat`. It requests a protective cycle for this book's
  retained sleeves only.
- **An exit is accepted but not filled.** Cancel only that order:
  `"$MANTIK" alpaca-paper --action cancel --client-order-id ID` with the runtime's
  journal, credentials and account flags, then read it back. A pending exit is a
  day order and expires at the close.
- Never cancel all orders or close all positions on the account, and never act
  on an order or position this book did not reserve.

## Evidence to keep

Keep everything under `$OBS` and the runtime directory, outside Git, mode 0600
files in mode 0700 directories:

- `checkout-commit`, `identities.sha256`, the safety policy and wrappers
  (the wrappers hold paths, not secret values);
- preflight and final account readbacks, dumps and their SHA-256;
- `book-established.json`, `book-closed.json`, sync and reconciliation output;
- `supervisor.jsonl`, `collector.*`, `serve.*`, and every unit's PID file;
- `outage/events.jsonl`, `outage.out`;
- every `converse-*` capture, `converse-journal/`, `subscription-journal/`,
  `subscription-*.json` and `readiness-*.json`;
- the analyst budget hashes and `SHA256SUMS`.

`api-token` and `api-header` hold the session's service token. Delete them after
the run, or keep them only in the private directory. Post a summary with hashes
on #24, not the files.

## Known limits

- No real conversation has run through `claude-opus-5-5`. This observation
  does not need one.
- The probe makes no market judgement; the observation shows protection and
  ledger continuity, not strategy behaviour.
- The analyst forward windows have ended, so no model-driven sleeve holds
  exposure here. The contract test covers that case on fixtures.
