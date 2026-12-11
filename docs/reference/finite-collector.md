# Finite leased Alpaca quote collector

`alpaca-run-collector` combines a declared finite quote session, collector
ownership, and fenced journal delivery. It acquires an existing registration's
lease, renews ownership before each acquisition and delivery, delivers each
retained input, and records a bounded stop at the end. It starts no persistent
scheduler or service worker.

## Prepare and run

Initialize an empty private journal explicitly:

```bash
./bin/mantik alpaca-journal --journal "$MANTIK_CAPTURE_JOURNAL" --init
```

The result contains `journal_id`. Inspection without `--init` still requires
an existing journal and never recreates a missing one. Register that journal
through the [collector API](feed-collectors.md), with the exact receiver, feed,
symbol, prospective evidence class, opaque access receipt reference, and
`lease_seconds: 300`. This command uses an existing registration; it does not
grant provider access or replace a registration.

Create a finite session spec:

```json
{
  "id": "iex-spy-run-001",
  "count": 2,
  "interval_seconds": 5,
  "collection": {
    "id": "",
    "capability": "latest_quotes",
    "feed": "iex",
    "symbols": ["SPY"],
    "access_ref": "alpaca-iex-access-receipt",
    "max_quote_age_seconds": 60
  }
}
```

Use the existing private credential-file format from
[bounded acquisition](alpaca-journal.md#one-bounded-acquisition): a current-user
regular file with mode 0600 containing only `key` and `secret`. Do not put
credentials in the spec, API registration, terminal arguments, or Git.

```bash
./bin/mantik alpaca-run-collector --journal "$MANTIK_CAPTURE_JOURNAL" \
  --spec /private/path/session.json \
  --credentials-file /private/path/alpaca-credentials.json \
  --api-url http://127.0.0.1:40880 --receiver-id RECEIVER_ID \
  --collector-registration-id spy-iex \
  --collector-owner-id iex-spy-run-001-owner
./bin/mantik alpaca-collector-status --journal "$MANTIK_CAPTURE_JOURNAL" \
  --collector-id iex-spy-run-001
```

Receiver and registration placeholders must match actual readbacks. The first
collector supports one registered stock symbol and `latest_quotes`, with
1–16 acquisitions and 1–300 seconds of pacing after each retained/delivered
sample. Calendar collection is separate by default; the opt-in mode below coordinates
a fresh calendar with its quote window. A run has a
two-hour deadline; each acquisition and delivery has at most two minutes.
Control requests have five-second deadlines.

## Optional regular-session window

Add `--regular-session-seconds 300` to the same invocation to opt into
calendar-first collection. The value is a wall-clock limit of 1–3,600 seconds
starting at the retained collector intent. The quote spec still declares
1–16 samples, with pacing restricted to 1–30 seconds in this mode. Omitting the
flag, or passing zero, preserves the existing quote-only behavior. A new run
identity is required when changing the mode or duration.

After claiming the fixed generation, the collector acquires one fresh calendar
for the intent's New York date through the later of the deadline's New York date
and the next date, at most two dates. It uses the registered symbol/access reference and derives the calendar
capture identity as `RUN_ID-calendar`. It retains, admits and publishes the
calendar before any quote request. A known closed session ends the run without
waiting for a future open or making a quote request. Unknown/failed calendar
history, failed admission or publication, and uncertain time stop the run.

A valid open calendar bounds quote activity by both the declared deadline and
its regular-session close, including an early close. The collector checks the
calendar before and after renewal and pacing. Acquisition and delivery contexts
also inherit the earlier deadline. A quote that becomes unusable or stale by
post-publication inspection is retained and published as evidence, then stops
further acquisition. Session classification and freshness use the existing
normalizer/coverage contract; the client does not invent session times or
loosen age/price requirements. A response interrupted by a deadline retains its
original attempt history rather than claiming successful acquisition.

Preflight budgets include one extra journal capture/collection, up to two extra
admissions, calendar control requests, and artifact headroom before claiming.
The journal remains exclusively owned, but other server writers can consume
shared capacity after preflight. Server admission and raw-publication limits
remain authoritative at mutation: exhaustion
stops the run and retains the acquisition; no history is pruned or replaced.
The existing server-wide bounds still apply. The maximum duration does not
expand the declared count or retention capacity. Within one run there is no
mid-window calendar refetch, overnight wait, automatic restart, catch-up or
capacity reset. Each new regular-session run refreshes its own calendar once.
Use `alpaca-collector-loop`, below, to repeat runs.

Regular-session intent/result artifacts use v3; v1/v2 history remains readable.
`calendar` reports the retained calendar collection, `calendar_published`
requires its validated publication receipt, and `published` continues to count
**quote** publication receipts only. Full completion requires the calendar,
all declared quotes and acknowledgements, publication receipts, and confirmed
lease release. The calendar may normalize to zero inputs for an empty date
range response; its raw publication is still required.

`stop_code` distinguishes `declared_count_completed`, `regular_session_closed`,
`window_deadline`, `calendar_unavailable`, `clock_backwards`, `quote_unusable`,
`cancelled`, and `collector_failed`. Ending at close/deadline before the declared
count is `stopped`, not full completion. The CLI returns a nonzero result for
stopped runs, including a known closed session: inspect the retained code and
actual runtime/lease before deciding on a new run. Known-lease cleanup still has
its independent five-second deadline; an unconfirmed release stays unconfirmed.
A stopped or incomplete identity never resumes automatically.

`state: stopped` describes acquisition termination. It does not imply
`stop_confirmed: true`. Cleanup can time out before the server applies stop, or
the server can apply stop while its reply is lost. Both retain an unconfirmed
result and the original fenced stop request. A confirmed result requires the
retained valid stop receipt; a later status read cannot infer confirmation from
elapsed time or a stopped acquisition record.

An unapplied stop may leave the declared lease current until its existing
300-second expiry. Expiry prevents new submissions and renewal by that
generation; exact historical delivery readback remains a separate recovery path.
Stopping does not extend the lease. A lost claim reply supplies no trusted
generation and is never followed by a guessed stop. Inspect actual server and
runtime state before explicit recovery. Never treat the local deadline as proof
of immediate server release.

Regression scenarios cover deadline termination with both an unapplied stop
timeout and an applied stop whose reply is lost. They require truthful
confirmation, retained stop intent, finite lease expiry, refusal of expired
renewal, and exact stopped replay without more acquisition or control requests.
The real-deadline test permits unconfirmed cleanup while retaining those safety
checks. These tests use local manufactured evidence; they do not qualify an
existing collector's recovery, restart a terminal observation, or complete #25.


These windows coordinate evidence acquisition only. They do not prove
continuous feed availability, collector OS liveness, strategy performance,
profitability, or authority to execute an order.

## Ownership and delivery

The journal must be empty or fully acknowledged with the same receiver and
collector registration binding. Pending/uncertain delivery must be inspected
and recovered explicitly before another collector run. A regular-session run
is the exception: it first delivers what an earlier run on the same binding
read but could not deliver, under its own lease. A new, explicitly named
finite run can reuse a fully acknowledged journal within its remaining capacity.
The command checks journal and registry retention budgets before claiming.

The required 300-second lease exceeds each bounded acquisition/delivery
deadline. The collector renews before acquisition and again before delivery.
Pacing waits are split into at most 30-second parts, with renewal before each
part. The lease generation from the accepted claim stays fixed throughout the
run; the client never adopts a replacement generation from a later snapshot.
The server's transactional admission fence remains authoritative if the client
stalls, loses ownership, or encounters a clock change.

Every acquisition uses the existing retained request/response protocol. Missing
or quarantined quote evidence is delivered as such; collection success does
not make it a usable price. Delivery verifies receiver readback before recording
an acknowledgment. A lost delivery response stops the run with the input and
attempt intact. The existing [fenced submission recovery](collector-submission.md)
can reconcile an already accepted input after expiry or stop, without another
submission.

After each acknowledged delivery, the collector saves the exact raw publication
request, posts it to `/v1/feed-evidence`, validates the canonical capture digest,
registration and fixed owner/generation, then saves the receipt before another
sample. Publication and delivery share a two-minute deadline. A lost publication
response permits at most three identical publication attempts within that
deadline; no new generation or provider read is used for a retry. A rejected,
unconfirmed or mismatched publication stops further acquisition and preserves
the request for explicit inspection. The known lease still receives bounded
cleanup. An older server without this endpoint cannot complete a new run.
Only captures acquired by this run are published automatically; older journal
captures require explicit publication. Server publication capacity exhaustion
also stops the run without deleting evidence or pruning history.

Control requests and successful receipts are retained separately in the journal,
before subsequent work. Request IDs include journal and run identity. A lost
claim response allows no acquisition and has no trusted generation to stop.
A lost renewal stops further work; a known generation can still be released.
Cancellation uses a separate five-second cleanup context to request a stop.
A lost or rejected stop is reported as unconfirmed, even if collection and
delivery finished. A stop receipt declares lease release, not process liveness.

## Retained outcomes and recovery

Collector status reads the private intent, control history, session, and terminal
receipt. It reports `completed`, `stopped`, or `incomplete`; it does not inspect
processes or infer that an incomplete run is alive. Completion requires the
declared captures, acknowledged delivery, validated raw publication receipts,
and a verified stop receipt. `published` counts receipts for this run;
`publication_required` distinguishes receipt-requiring v2/v3 runs from
historical v1 results.
Historical v1 completion remains readable and does not imply raw publication.

An exact completed invocation returns retained history without claiming,
renewing, fetching, or submitting again. Changing the spec, owner, receiver, or
registration under the same identity conflicts. A stopped or incomplete run
does not automatically resume, retry control requests, reacquire a lease, or
catch up missed samples. Inspect actual runtime handles, server ownership and
command history, and private acquisition/delivery attempts before choosing an
explicit recovery action or a new run identity. A status receipt alone cannot
authorize replacing a live process.

Collector control artifacts are private journal evidence and travel with
[journal archives](alpaca-archives.md). Existing archive verification retains
their bytes; collector-status performs their semantic inspection. A crash or
partial local publication preserves unfinished evidence. Restoring a journal
does not activate a collector. Older clients do not implement this orchestration;
use the current revision for collector inspection and recovery.

This finite command can read authorized market data and open research work. It
does not change fixture execution, configure global feed coverage, prove
profitability, or enable orders. Provider entitlement, usable fresh-price
coverage, prospective strategy evaluation, and live-money execution retain
their separate gates.

## Repeating runs

`alpaca-collector-loop` repeats finite regular-session runs on one journal and
registration until the process is stopped. It takes the same `--journal`,
`--spec`, `--credentials-file`, `--api-url`, `--receiver-id` and
`--collector-registration-id` flags. The spec's `id`, at most 15 characters, is a
prefix: each run's session and owner are that prefix plus the UTC second it
started. `--regular-session-seconds` limits each run and defaults to 480.

Runs follow one another directly during a session. When a run finds the market
closed, the loop waits until the next weekday 09:30 New York, but at most three
hours. It then runs again, which reads and publishes a fresh calendar. This keeps
the calendar inside the 24-hour age limit that
[feed readiness](feed-readiness.md) enforces, with room for seven missed
attempts. Each calendar read covers its own New York date and the next one, so
the evidence still covers the hours after midnight. A market holiday costs
refreshes until the loop reaches the next weekday morning, and a run on a
holiday weekday finds the market closed. Any other stop waits one minute, and
five consecutive failed runs end the process with an error. Each run's status is
printed as JSON.

A closed run reads one calendar and sends four registry commands (claim, two
renewals and stop). A weekend, from Friday's close to Monday's open, takes about
22 of them. A four-day holiday weekend takes about 30: 30 of the journal's 256
captures and 120 of the registry's 4,096 commands. The paper retention worker
rotates the feed registry at 2,048 commands, so closed hours stay far from both
limits.

The credentials file holds either `key` and `secret`, or one `oauth_token`, as
for the other Alpaca read commands. The loop and the other collection commands
never print the token.

With `--archive-root`, the loop rolls the journal over before a run in three
cases, so nothing an earlier run left can stop it:

- The run would not fit in the journal's 256 captures or 256 collection slots.
- The last run failed. The receiver's retention worker may have rotated away
  inputs the journal had delivered, which the journal checks on every delivery,
  or failed reads may have used up its collection slots.
- Inputs that the last run carried are still undelivered. A run first delivers
  what its predecessor left, so each input gets one more run. After that, such
  as for an input the receiver keeps refusing, the rollover archives it
  undelivered and counts it in the record's `undelivered` field.

A rollover exports the journal to a new `JOURNAL_ID-NNNNNN` directory, verifies
the export, records it in a hash-chained `rollover-NNNNNN.json` kept in the
journal, and removes the exported working files. Apart from that third case, a
rollover refuses while any input is unacknowledged. A crash partway
through finishes the next time the journal opens, and the journal keeps its
identity and binding. An export that stopped before its record was written is
renamed `JOURNAL_ID-NNNNNN.interrupted-TIME` and the next rollover uses the
name. Each export can be checked and restored with the existing
[archive commands](alpaca-archives.md).

Without `--archive-root`, or once the server's feed limits are reached, the loop
ends with an error rather than pruning anything. It does not yet support
unattended operation past the server limits; #285 tracks that work.

## Running the loop as a service

These steps keep the `feed_coverage` readiness scope ready through a week,
including nights and weekends. Replace every placeholder with your own value.
The symbol is a parameter; nothing here is specific to one stock.

1. Initialize the journal and a private archive directory. Both paths must be
   absolute. The result contains `journal_id`.

   ```bash
   mkdir -p -m 0700 "$HOME/.local/share/mantik/feed-archives"
   ./bin/mantik alpaca-journal --journal "$HOME/.local/share/mantik/feed-journal" --init
   ```

2. Write the credentials file, mode 0600, with one of these bodies:

   ```json
   {"key": "KEY_ID", "secret": "SECRET"}
   ```

   ```json
   {"oauth_token": "TOKEN"}
   ```

3. Write the session template. Its `id` is at most 15 characters and prefixes
   each run. `collection.id` stays empty. The default 480-second window fits 14
   quotes 30 seconds apart, with a second or two to read each one.

   ```json
   {
     "id": "feed",
     "count": 14,
     "interval_seconds": 30,
     "collection": {
       "id": "",
       "capability": "latest_quotes",
       "feed": "iex",
       "symbols": ["SYMBOL"],
       "access_ref": "ACCESS_REF",
       "max_quote_age_seconds": 60
     }
   }
   ```

4. Read the receiver id, then register the collector. The `journal_id` is from
   step 1, `access_ref` matches the spec, and the lease must be 300 seconds.
   Do not claim the lease: the loop claims it for every run.

   ```bash
   curl -s -H "Authorization: Bearer $MANTIK_API_TOKEN" http://127.0.0.1:40880/v1/feed-collectors
   curl -s -H "Authorization: Bearer $MANTIK_API_TOKEN" -H 'Content-Type: application/json' \
     -X POST http://127.0.0.1:40880/v1/feed-collectors -d '{
       "receiver_id": "RECEIVER_ID",
       "command": {
         "request_id": "register-feed-1",
         "operation": "register",
         "registration_id": "REGISTRATION_ID",
         "registration": {
           "id": "REGISTRATION_ID",
           "provider": "alpaca",
           "feed": "iex",
           "symbol": "SYMBOL",
           "evidence_class": "prospective_market_unqualified",
           "journal_id": "JOURNAL_ID",
           "access_ref": "ACCESS_REF",
           "lease_seconds": 300
         }
       }
     }'
   ```

5. Write the readiness policy file and start `serve` with it. Restart the
   service once; the file is read at startup.

   ```json
   {
     "schema": "mantik-feed-readiness-policy-v1",
     "receiver_id": "RECEIVER_ID",
     "required_registrations": ["REGISTRATION_ID"]
   }
   ```

   ```bash
   ./bin/mantik serve --listen 127.0.0.1:40880 --feed-readiness-policy /private/mantik/feed-readiness.json
   ```

6. Write `~/.config/mantik/feed-collector.env`, mode 0600. It holds the API
   token, so keep it private:

   ```text
   MANTIK_API_TOKEN=...
   FEED_JOURNAL=/home/USER/.local/share/mantik/feed-journal
   FEED_ARCHIVES=/home/USER/.local/share/mantik/feed-archives
   FEED_SPEC=/home/USER/.config/mantik/feed-session.json
   FEED_CREDENTIALS=/home/USER/.config/mantik/alpaca-credentials.json
   FEED_RECEIVER_ID=RECEIVER_ID
   FEED_REGISTRATION=REGISTRATION_ID
   ```

   Add `FEED_API_URL=...` to override the default `http://127.0.0.1:40880`.

7. Install and start the unit:

   ```bash
   mkdir -p ~/.config/systemd/user
   cp scripts/systemd/mantik-feed-collector.service ~/.config/systemd/user/
   systemctl --user daemon-reload
   systemctl --user enable --now mantik-feed-collector
   journalctl --user -u mantik-feed-collector --since today
   curl -s -H "Authorization: Bearer $MANTIK_API_TOKEN" 'http://127.0.0.1:40880/readyz?scope=feed_coverage'
   ```

The unit restarts the loop ten minutes after it ends with an error, which
happens after five failed runs in a row. Run the paper retention worker as
well, so the registry rotates before its limits.
