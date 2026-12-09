# Social and copy sources (#14, #15)

**Status: the owner chose Bluesky first and X second on 2026-12-07 (decision
31). Observed 2026-12-07.** The filing plan for #15 is a proposal. Mantik's
[free-data rule](../plans/trading-system.md) applies: no paid feed or
subscription to start.

## Short answer

- **#14 social intake:** Bluesky. Reading needs no account or key, and new
  posts, deletions and reposts arrive on a free live feed.
- **X:** second source, once the owner buys API credits. The owner's app
  credentials are stored and checked; nothing is read until then.
- **#15 copy observations:** free SEC filings. Form 144, Form 4 and Schedule
  13D arrive within days. Form 13F and congressional reports arrive weeks or
  months late, so they suit research, not following.

## Sources that are closed or paid

| Source | State on 2026-12-07 |
| --- | --- |
| X | Every read is billed; there is no free allowance ([X pricing](https://docs.x.com/x-api/getting-started/pricing)). |
| Reddit | New apps need Reddit's approval, and new requests reportedly closed on 2026-10-31 ([rumoro](https://rumoro.dev/blog/reddit-api)). |
| StockTwits | No self-serve developer access; its [terms](https://stocktwits.com/terms) forbid unauthorized automated access. |
| Mastodon | Free, but the owner does not want it. Not checked for finance accounts. |

## Bluesky

Bluesky's public API (`public.api.bsky.app`) reads profiles and posts without
login. Each account has a permanent DID, so the identity holds when a handle
changes. The live feed carries new posts, deletions and reposts. Bluesky has
no post edits; the owner does not need them, so #14 covers edits only for
sources that have them.

Bluesky's own list of finance accounts is in
[The Smart Money Is on Bluesky](https://www.bsky.social/about/blog/01-19-2026-the-smart-money-is-on-bluesky).
Their last 30 posts, read on 2026-12-07:

| Account | Kind | Activity |
| --- | --- | --- |
| `carlquintanilla.bsky.social` | Market headlines (CNBC) | About 9 posts a day; 22 of 24 named a ticker |
| `wsj.com`, `financialtimes.com` | News | 24 and 56 posts a day |
| `peark.es` | Markets strategist | About 8 a day |
| `edwardnh.bsky.social` | Strategist | About 6 a day |
| `unusualwhales.bsky.social` | Options flow, congressional trades | About 2 a day |
| `footnoted.bsky.social` | SEC filings | 7 of 30 named a ticker |
| `fullcarry.net` | Bond trader | About 2 a day |
| `roryjohnston.bsky.social` | Oil analyst | About 1 a day |

Economists such as `jc-econ`, `claudia-sahm`, `justinwolfers`,
`josephpolitano` and `conorsen` were active but rarely named tickers.
`barrons.com` and `firstadopter` had not posted for 361 and 208 days. None of
these accounts was seen reporting its own trades. They suit posts that start
research, not copy-follow.

## X

The owner's X app key pair and bearer token are stored in the operator's
Mantik configuration directory, mode 0600, outside Git. On 2026-12-07 X's
token endpoint, which is not billed, returned the stored bearer token for the
key pair, so the credentials are valid. The account has no credits, so every
read fails until the owner buys some.

Prices from [X's pricing page](https://docs.x.com/x-api/getting-started/pricing)
on 2026-12-07, which says they may change:

- $0.005 per post read and $0.010 per user lookup.
- A post read again within the same UTC day is charged once.
- At most 3 million post reads a month.
- $20 of free credit after the first purchase.

Twenty accounts posting 10 times a day would be about 6,000 reads, or $30, a
month. Checking for deletions means reading posts again on later days, which
costs more.

Plan once credits exist:

1. The owner buys credits and sets a monthly spending limit in X's developer
   console.
2. Mantik reads with the bearer token only. It resolves each watched
   account's user ID once and keeps it, then reads that account's new posts
   with `since_id`, so each post is billed once.
3. Deletion checks run once a day, for seven days, and only for posts that
   started research.
4. A refusal for missing credits or a reached limit is a scoped
   `credits_exhausted` failure for the X watches. The connector does not retry
   until the next billing cycle or a new purchase.
5. X starts after the Bluesky connector meets #14's acceptance, through the
   same retained-provenance path. A person watched on both sources is one
   overlapping source, which must not multiply exposure (#15).

## Filings for #15 (proposed)

**Connector status:** the Form 4 / Form 144 intake described in
[SEC filings connector](../reference/owned-copy-sources.md#sec-filings-connector-15)
is implemented (decision 31 items 1–2), including Schedule 13D cover-page
holdings for issuer watches, structured Schedule 13G cover pages, and Form
13F information tables mapped by issuer name (research-only).
Congressional-report linking and any bounded-follow effect path remain
future #15 work.

EDGAR needs no account. Requests must carry a declared User-Agent with a
contact, and stay under 10 requests a second
([accessing EDGAR data](https://www.sec.gov/os/accessing-edgar-data)). EDGAR's
RSS feeds update every ten minutes, weekdays 06:00–22:00 Eastern; filings
received late in the day go out the next business day
([RSS feeds](https://www.sec.gov/structureddata/rss-feeds)).

| Filing | Who files | Deadline | Fit |
| --- | --- | --- | --- |
| Form 144 | An insider or affiliate selling restricted or control stock | When the sell order is placed; electronic since 2023-04-13 ([SEC](https://www.sec.gov/submit-filings/filer-support-resources/how-do-i-guides/file-form-144-electronically)) | Same day; a planned sale, not a fill |
| Form 4 | Officers, directors, 10% owners | Two business days after the trade | Days |
| Schedule 13D | An activist crossing 5% | Five business days; amendments two ([SEC fact sheet](https://www.sec.gov/files/33-11253-fact-sheet.pdf)) | Days |
| Schedule 13G | Passive holders over 5% | Amendments 45 days after quarter end | Weeks |
| Form 13F | Managers with $100 million or more | 45 days after quarter end | Up to about 135 days old |
| Congressional trade reports | Members of Congress | Within 30 days of notice, 45 days after the trade at most | Trackers report a median of 25–28 days, with 5–13% late, some by years ([tracker guide](https://pineify.app/congress-trades/guides/45-day-disclosure-rule)) |

Form 144, Form 4 and Schedule 13D are fresh enough for bounded paper follow.
Form 13F, Schedule 13G and congressional reports are research only. Unusual
Whales' Bluesky posts about congressional trades can be linked to the filed
reports, which is #15's third acceptance test: a social announcement linked to
the observed activity.

Congressional-report ingestion is assessed and blocked on source terms and
shape (2026-12-09): Senate eFD requires agreeing to statutory use limits
before searching, which automated commercial retrieval cannot take; House
periodic transaction reports are PDFs reporting amount *ranges*, not share
quantities, so they cannot become quantity-backed copy activities without
inventing numbers. Until a lawful machine-readable source with exact
quantities exists, congressional trades stay announcements-only (captured
via the Bluesky connector when posted), not observed activity.
