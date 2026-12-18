# Portfolio inbox

This private operator command reads retained Kalshi records and prints one
strict `service.PortfolioInbox` JSON object. It has no grant, estimate,
dispatch, broker, or database write path.

Export `DATABASE_URL` privately and use the promoted sleeve bound to the portfolio runtime.

```sh
set -e
umask 077
mise exec -- go run ./scripts/portfolio-inbox \
  --book main-kalshi --sleeve main-longshot > /private/portfolio/inbox.next
chmod 600 /private/portfolio/inbox.next
mv -T /private/portfolio/inbox.next /private/portfolio/inbox.json
```

It replays only the registered `kalshi-longshot-v1` recipe at the current UTC
clock. The source must be fresh, the book must have exactly one promoted sleeve
without an automatic recipe, and each decision must have one live in-scope
intent. The output retains post-only bids. The main allocator can size these
when a separate producer supplies valid estimates and dispatch terms. Missing, stale, held, resting, settled, multi-leg, or
otherwise unavailable opportunities produce an empty inbox.

The command opens PostgreSQL with `default_transaction_read_only=on` and does
not run migrations. Its output has no account IDs, credentials, raw sources,
or order authority. A separate portfolio estimate and approval remain required
before any entry can be funded.
