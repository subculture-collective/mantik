# Weather probabilities and outcome calibration

Issue #87 adds an opt-in research path for Kalshi daily-high temperature
markets. It does not place orders, size positions or simulate fills. Since
#403 a service worker forecasts and settles these markets on a schedule
([below](#the-weather-worker)). Forecasts are real provider inputs when collected; the fixed model is
an **unqualified baseline**. Brier scores and buckets measure its calibration
after settlement. They do not establish profitability or forecast accuracy in
advance, and they do not automatically refit the model.

## Supported contracts and inputs

Next-day daily-high series are supported for the stations in the table
below. Each market is accepted only when its event ticker names a listed
series and its rules name that series' NWS climate site, "maximum temperature"
and Fahrenheit. The event date and the station identifier are checked
against the venue's rules. Unsupported series, custom strikes, partial current
days, closed markets and markets with a result are refused. Minimum-temperature
markets and other stations need a separately reviewed station entry.

### Stations

Reviewed 2026-12-13. Kalshi's rules for every series read "the maximum
temperature recorded at <city> (CLI<code>) for <date> ... according to The
Weather Company"; the contract terms
(`assets.kalshi.com/regulatory/product-certifications/GLOBALTEMPERATURE.pdf`,
the `contract_url` of each series) say the station is the primary official NWS
station of the area. Each CLI code was matched to its NWS climate report
(`api.weather.gov/products/types/CLI/locations/<code>`, whose text names the
city and carries the same `CLI<code>` header), and each station identifier was
read from `api.weather.gov/stations/<ICAO>`. The timezone is the station's
NOAA `/points` timezone, which Open-Meteo accepted for the same coordinates.
Louisville's NOAA station record says `America/Kentucky/Louisville`, but its
`/points` timezone is `America/New_York` (the same civil day), which the model
requires to match.

| Series | Station | Climate site | Civil timezone | Model |
| --- | --- | --- | --- | --- |
| `KXHIGHCHI` | `KMDW` Chicago Midway | `CLIMDW` | `America/Chicago` | v1 |
| `KXHIGHNY` | `KNYC` Central Park | `CLINYC` | `America/New_York` | v1 |
| `KXHIGHAUS` | `KAUS` Austin-Bergstrom | `CLIAUS` | `America/Chicago` | v2 |
| `KXHIGHMIA` | `KMIA` Miami | `CLIMIA` | `America/New_York` | v2 |
| `KXHIGHLAX` | `KLAX` Los Angeles | `CLILAX` | `America/Los_Angeles` | v2 |
| `KXHIGHDEN` | `KDEN` Denver | `CLIDEN` | `America/Denver` | v2 |
| `KXHIGHPHIL` | `KPHL` Philadelphia | `CLIPHL` | `America/New_York` | v2 |
| `KXHIGHTBOS` | `KBOS` Boston Logan | `CLIBOS` | `America/New_York` | v2 |
| `KXHIGHTDC` | `KDCA` Washington National | `CLIDCA` | `America/New_York` | v2 |
| `KXHIGHTATL` | `KATL` Atlanta | `CLIATL` | `America/New_York` | v2 |
| `KXHIGHTSEA` | `KSEA` Seattle-Tacoma | `CLISEA` | `America/Los_Angeles` | v2 |
| `KXHIGHTMIN` | `KMSP` Minneapolis-St. Paul | `CLIMSP` | `America/Chicago` | v2 |
| `KXHIGHTPHX` | `KPHX` Phoenix Sky Harbor | `CLIPHX` | `America/Phoenix` | v2 |
| `KXHIGHTLV` | `KLAS` Las Vegas | `CLILAS` | `America/Los_Angeles` | v2 |
| `KXHIGHTDAL` | `KDFW` Dallas/Fort Worth | `CLIDFW` | `America/Chicago` | v2 |
| `KXHIGHTHOU` | `KHOU` Houston Hobby | `CLIHOU` | `America/Chicago` | v2 |
| `KXHIGHTSFO` | `KSFO` San Francisco | `CLISFO` | `America/Los_Angeles` | v2 |
| `KXHIGHTSATX` | `KSAT` San Antonio | `CLISAT` | `America/Chicago` | v2 |
| `KXHIGHTNOLA` | `KMSY` New Orleans | `CLIMSY` | `America/Chicago` | v2 |
| `KXHIGHTOKC` | `KOKC` Oklahoma City | `CLIOKC` | `America/Chicago` | v2 |
| `KXHIGHTSDF` | `KSDF` Louisville | `CLISDF` | `America/New_York` | v2 |
| `KXHIGHTSAN` | `KSAN` San Diego | `CLISAN` | `America/Los_Angeles` | v2 |
| `KXHIGHTEWR` | `KEWR` Newark | `CLIEWR` | `America/New_York` | v2 |
| `KXHIGHTTTN` | `KTTN` Trenton-Mercer | `CLITTN` | `America/New_York` | v2 |

Not added: `KXHIGHHOU`, `KXHIGHOU` and `KXHIGHTEMPDEN` (settle on an NWS
climatological report, not The Weather Company, and have no open market),
`KXHIGHTKSAN` (no open market), `KXHIGHUS` (national high, no station),
`KXHIGHNYD` (hourly directional) and every series in degrees Celsius or
outside the United States (`KXHIGHC*`, `KXHIGHT<ICAO>` such as Tokyo or
London): their stations and units are outside this model's NOAA inputs.

`daily-high-normal-v2` is `daily-high-normal-v1` with the same inputs, math and
calibration rule, applied to the stations marked v2. v1 keeps Chicago and New
York only, so its predictions, its calibration and every recipe built on it
are unchanged. Calibration is per model version, not per station, and the
versions are never pooled: report v2 with
`GET /v1/kalshi/calibration/daily-high-normal-v2` or
`kalshi-weather-calibration --model-version daily-high-normal-v2`.

Inputs come from fixed public HTTPS endpoints, without credentials:

1. The Kalshi market response supplies identity, rules, close time and numeric
   strike bounds. The model never guesses a strike from the ticker or title.
2. NOAA station metadata supplies the forecast coordinates. `/points` supplies
   the station's hourly forecast path; only NOAA's documented gridpoint hourly
   path can be followed.
3. NOAA hourly Fahrenheit temperatures must cover the current hour and the
   entire target day, without missing, duplicated or overlapping target hours.
   The forecast generation time must precede collection and be at most six
   hours old.
4. The same NOAA station's latest Celsius observation is converted to
   Fahrenheit. Missing temperatures, future observations and observations more
   than two hours old are refused. NOAA can publish its latest reading before
   the temperature passes quality control. When that reading has no
   temperature, the model reads the station's six most recent observations
   and uses the newest one that passes the same rules. That list is kept as
   evidence too.
5. Open-Meteo supplies `temperature_2m_max` for the exact target date and
   Fahrenheit unit. Missing, null, wrong-date and wrong-timezone values fail.

The target forecast day uses the station's civil timezone from the table,
checked against NOAA's point metadata. Hourly coverage
follows local midnight to the next local midnight, including 23-hour and
25-hour daylight-saving transition days. The day comes from the market event
date rather than an inference from its close time. NOAA station temperatures and gridded
forecasts can differ from the venue's final resolution source. The venue's
current rules identify The Weather Company; NOAA observations are input
context, never substituted for that final result.

## Model and persistence

`daily-high-normal-v1` models the daily high with a normal distribution in
Fahrenheit. Let `N` be the maximum NOAA hourly forecast over the target day,
`O` Open-Meteo's daily high, `S` the station's latest temperature, and `H` the
NOAA forecast for the current hour:

```text
mean = (N + O) / 2
sigma = sqrt(3^2 + ((N - O) / 2)^2 + ((S - H) / 2)^2)
```

The 3°F uncertainty floor is a declared baseline parameter, not an estimated
error rate. Forecast disagreement and station/grid disagreement widen its
uncertainty. The two forecasts are not assumed to be independent ensemble
members. Integer Fahrenheit resolution uses a half-degree continuity
correction: `greater 70` means at least 71 (boundary 70.5), `less 70` means
at most 69 (69.5), and `between 70 and 72` includes 70, 71 and 72
(boundaries 69.5 and 72.5). Noninteger and unsupported bounds are refused.

Every input retains its complete original response, URL, SHA-256 and local
observation time. NOAA's generation/observation clocks are also validated.
Open-Meteo's current endpoint does not supply a model issue time here; its
availability clock is the local response collection time. Collection does not
invent forecast vintages or reconstruct historical inputs from current APIs.
`AsOf` is assigned after collection; no input may have a later observation.
The model therefore supports forward collection, not historical backfilling.

The existing private raw journal fsyncs each bounded HTTP body before parsing,
including malformed, partial and error responses. Capture errors stop the
command. The same 1 MiB response limit, ten-second request timeout and refusal
to follow redirects apply to weather reads.

Schema 119 adds append-only prediction and settlement tables. The prediction
payload includes the complete model inputs and output; its SHA-256 is the
prediction ID. PostgreSQL assigns `RecordedAt` and enforces
`AsOf <= RecordedAt < CloseTime`. The command returns a prediction only after
its transaction commits. Backdating a caller-supplied clock cannot admit a
new late prediction. Exact retries retrieve the original receipt, including
after close; conflicting contents are refused. Forecast reruns create new
observations and retain their own predictions.

Settlement requires a venue `finalized` status, a binary `yes`/`no` result and
a settlement timestamp after close and no later than collection. Canceled,
voided, preliminary and fractional outcomes remain unscored. A settlement
without a stored prediction is refused. Polling the same final result keeps
the first response; a conflicting result or settlement time fails. Updates,
deletes and truncation are blocked on both tables.

## Commands and reports

Build with `mise exec -- make build`. All three commands accept an isolated
Mantik `--database-url` or `DATABASE_URL`. The two provider commands also
require `--journal` (absolute path, private mode 0700) and `--market-ticker`.
Their full help is available through:

```sh
./bin/mantik kalshi-weather-predict --help
./bin/mantik kalshi-weather-settle --help
./bin/mantik kalshi-weather-calibration --help
```

Run `kalshi-weather-predict` with a supported next-day ticker obtained from
`kalshi-collect`. After the venue finalizes that same ticker, run
`kalshi-weather-settle`. Run `kalshi-weather-calibration` to report retained
outcomes without any network request. The weather worker below runs the first
two on a schedule.

Calibration accepts `--model-version` (defaults to `daily-high-normal-v1`)
and an optional RFC3339 `--as-of` cutoff. Only predictions stored by the cutoff
and final results both observed and stored by it are visible. For each market
and model version, the **earliest stored prediction** is the scoring unit;
recorded-time ties use the prediction ID. This prevents frequent polling from
overweighting a market. Every later prediction remains available in storage.

The report includes prediction, settled and pending counts, mean Brier score
`mean((p - outcome)^2)`, and ten fixed probability buckets: `[0, 0.1)` through
`[0.9, 1]`. Each bucket reports count, mean prediction, observed yes frequency
and mean Brier score. Empty buckets and an aggregate with no settled outcomes
have null metrics. Versions are not pooled. Reports do not mutate predictions
or fetch newer provider data.

## The weather worker

`mantik serve --kalshi-weather --kalshi-weather-journal=<dir>` runs the
forecasts and settlements without anyone running commands (#403). The
journal is a dedicated absolute private directory (mode 0700) that keeps
every Kalshi, NOAA and Open-Meteo response before it is read. The worker
uses no credentials and has no trading authority.

The worker runs a cycle every hour, and at 10:00 New York time:

1. **Forecast**, from 10:00 New York time until midnight. It lists every open
   market of each supported series from Kalshi, all pages, and forecasts each
   open next-day market that has no stored prediction under its station's
   model version. Each market is forecast once: calibration scores only the earliest
   prediction per market, so forecasting more often would not speed it up.
   Other open markets are skipped with the refusal a forecast would give
   (`weather baseline requires an open next-day market` for today's markets,
   `unsupported daily-high market or station rules` for others); the cycle's
   log counts them by reason. A market that fails, for example during a NOAA
   outage, is tried again in the next cycle while it is still open. When the
   pass forecasts some markets but not others, as when one station's latest
   NOAA observation has no temperature, the missed markets are logged as
   gaps and the cycle does not fail. The pass fails only when it forecasts
   none.
2. **Settle**. For every forecast market that closed in the last 30 days and
   has no stored result, it reads the market from Kalshi and records the
   final result. A market Kalshi has not finalized waits for the next cycle;
   a canceled or voided one is never scored and is no longer read after 30
   days.

After a failed cycle the worker tries again in 15 minutes, then 30, then
every hour. A failed market or provider never stops the worker or the other
markets.

`GET /v1/kalshi/calibration` returns the same report as
`kalshi-weather-calibration` for `daily-high-normal-v1` at the current time;
the v2 stations report at `/v1/kalshi/calibration/daily-high-normal-v2`.
It reads no provider, works with the worker off, and refuses query
parameters.

`mantik readiness --scope kalshi_weather`, `/v1/readiness/kalshi_weather`
and `/readyz?scope=kalshi_weather` report the `kalshi_weather` capability:

| Status | Code | When |
| --- | --- | --- |
| `not_configured` | `kalshi_weather_not_configured` | The service runs without `--kalshi-weather` |
| `ready` | `kalshi_weather_running` | The last cycle ran in the last 3 hours, and at most one cycle in a row failed |
| `degraded` | `kalshi_weather_not_started` | No cycle has finished since the start |
| `degraded` | `kalshi_weather_failing` | Its last 2 cycles failed: a Kalshi, NOAA, Open-Meteo or storage outage |
| `degraded` | `kalshi_weather_stalled` | No cycle finished in the last 3 hours |

The evidence reference names the last market forecast or settled, as
`kalshi_market:<ticker>`.

With 24 stations and about six markets each, the worker makes about 140
forecasts a day (12 from the two v1 cities), each reading six responses. The weather maker needs 20
settled markets in a calibration bucket, so it can quote after about one to
two months of forecasts.

Keep both new tables and the existing source tables together in backups.
Migration is additive; an older binary refuses schema 119. Rollback needs a
compatible binary or an isolated restored database, not deletion of evidence.
Raw captures, local databases and generated reports remain outside Git.

Verification uses loopback provider fakes, known numerical calibration cases,
and disposable PostgreSQL contracts for pre-close admission, exact/concurrent
retries, immutable evidence and cutoff visibility. These tests are synthetic
verification evidence, not measured calibration on settled real markets.

Provider references: [NOAA API documentation](https://www.weather.gov/documentation/services-web-api),
[Open-Meteo daily forecast fields](https://open-meteo.com/en/docs), and
[Kalshi market fields and results](https://docs.kalshi.com/api-reference/market/get-market).
