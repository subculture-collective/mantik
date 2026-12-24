# Kalshi poll and news forecasts, scored forward

This experiment asks two questions. Does a simple poll model, or a language
model that reads the news, forecast Kalshi markets better than their own price?
It reads public data, places no order and has no trading authority. The owner
approved collecting and scoring on 2026-12-23. Trading either forecast needs a
separate decision.

## Rules, fixed on 2026-12-23 before the first forecast

Each market gets one forecast per model, made once and never replaced. The
market's own forecast is the middle of its best bid and ask, read again right
after the model answers.

| Model | Markets | Forecast |
| --- | --- | --- |
| `poll-walk-v1` | Trump approval markets that close within 72 hours: `KXTRUMPAPPROVE` and `KXAPRPOTUS` (RealClearPolitics), `KXVHAPRPOTUS` and `KXTRUMPVH` (VoteHub) | Start from the last settled daily RealClearPolitics value, or from VoteHub's weighted average of its published polls. Add every past change of the daily value over the same number of days, and count how often the result falls in the market's range. |
| `news-sonnet-v1` | Up to 10 a day that opened in the last 24 hours and close within 30 days, with a spread of 10 cents or less and a middle price from 5 to 95 cents. One per event and two per series, in hash order. None from Kalshi's sports, crypto, financials, commodities or weather categories, and no company earnings calls. | `claude-sonnet-5-5` searches the web and answers with a probability. It is not shown the price and is told to ignore prediction-market prices. |

**Pass:** at least 20 settled days, and a daily t of -1.73 or lower on the
model's Brier score minus the market's. This is the bar
`internal/kalshi.PairedScores.BeatsMarket` sets for a forecast recipe. Markets
that settle on one day count as one day. A pass permits a proposal for a paper
trial, nothing more.

Known limits: the news model may still find a market price while searching,
which would make it look more like the market, not better than it. VoteHub's
free API can lag its website by days. The daily snapshot exists to measure
that, because the API shows only current poll weights and their history cannot
be fetched later.

## Running it

```sh
python3 -I research/kalshiforward/forward.py run --dir ~/.local/state/mantik-research/kalshi-forward
python3 -I research/kalshiforward/forward.py score --dir ~/.local/state/mantik-research/kalshi-forward
```

`run` saves the day's polls and markets, adds forecasts and records results. A
failed step is reported and does not stop the others. `--news 0` skips the
language model. `score` prints each model's comparison and how many
"what will X say" markets are open outside earnings calls: those markets
stopped appearing in mid-November 2026, and a paper trial waits for them.

`scripts/systemd/mantik-kalshi-forward.timer` runs it daily at 14:30 New York
time, after the daily approval market settles. It runs an installed copy, so a
later edit changes nothing until it is installed again:

```sh
install -m 755 research/kalshiforward/forward.py ~/.local/share/mantik/kalshi-forward.py
install -m 644 scripts/systemd/mantik-kalshi-forward.{service,timer} ~/.config/systemd/user/
systemctl --user daemon-reload
systemctl --user enable --now mantik-kalshi-forward.timer
```

To stop it, run `systemctl --user disable --now mantik-kalshi-forward.timer`.
The directory is private and stays out of Git.
