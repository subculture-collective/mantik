"""Diagnostic one-contract marks from the read-only sample.sql stream."""

import json
import sys
from bisect import bisect_left, bisect_right
from collections import Counter, defaultdict
from datetime import datetime, timedelta
from decimal import Decimal as D, ROUND_CEILING
from operator import itemgetter

AGE = timedelta(minutes=15)


def fee(price, rate, multiplier):
    return (rate * multiplier * price * (1 - price)).quantize(
        D("0.0001"), rounding=ROUND_CEILING
    )


def latest(rows, at):
    index = bisect_right(rows, at, key=itemgetter(0))
    return rows[index - 1] if index else None


def terms(data, ticker, at):
    market = latest(data["market", ticker], at)
    if not market or at >= datetime.fromisoformat(market[4]):
        return None
    _, event, kind, multiplier, _ = market
    override = latest(data["event", event], at)
    if not override:
        return None
    kind = override[1] or kind
    multiplier = override[2] or multiplier
    if (
        kind
        not in (
            "quadratic",
            "quadratic_with_maker_fees",
            "quadratic_with_combo_maker_fees",
        )
        or not multiplier
    ):
        return None
    return D(multiplier), D("0.0175") if kind != "quadratic" else D(0)


def top(book, side):
    return max(
        ((D(p), D(q)) for p, q in book[side + "_dollars"] if D(q) > 0),
        default=(None, None),
    )


def quote(book):
    yes, no = top(book, "yes"), top(book, "no")
    if yes[0] is None or no[0] is None or yes[0] + no[0] >= 1:
        return None
    return {"yes": yes, "no": no}


def replay(lines, *, by_event=False):
    data = defaultdict(list)
    trades = {}
    stats = defaultdict(Counter)
    marks = defaultdict(lambda: defaultdict(list))
    for line in lines:
        kind, ticker, when, *fields = json.loads(line, parse_float=D)
        at = datetime.fromisoformat(when)
        if kind == "trade":
            key = ticker, fields[0]
            row = at, *fields[1:]
            if trades.setdefault(key, row) != row:
                raise ValueError("conflicting print identity")
        else:
            if kind == "book":
                fields = [quote(fields[0])]
            data[kind, ticker].append((at, *fields))
    for rows in data.values():
        rows.sort(key=itemgetter(0))
    volume = Counter()
    for (ticker, _trade_id), (at, side, price, size) in sorted(
        trades.items(), key=lambda x: (x[1][0], x[0])
    ):
        series, event, _ = ticker.split("-", 2)
        group = f"{series}-{event}" if by_event else series
        counts, values = stats[group], marks[group]
        counts["prints"] += 1
        books = data["book", ticker]
        prior = latest(books, at)
        if not prior or at - prior[0] > AGE or not prior[1]:
            counts["no_prior"] += 1
            continue
        passive = "no" if side == "yes" else "yes"
        paid = D(price) if side == "yes" else 1 - D(price)
        entry, ahead = prior[1][passive]
        if entry != 1 - paid:
            counts["off_touch"] += 1
            continue
        key = ticker, prior[0], passive
        # One hypothetical lot per side per snapshot, behind displayed size.
        before = volume[key]
        if at > prior[0]:
            volume[key] += D(size)
        filled = before < ahead + 1 <= volume[key]
        if filled:
            counts["queue_crossings"] += 1
        fees = terms(data, ticker, at)
        if not fees:
            counts["unknown_terms_or_closed"] += 1
            continue
        multiplier, maker_rate = fees
        maker_cost = entry + fee(entry, maker_rate, multiplier)
        taker_cost = paid + fee(paid, D("0.07"), multiplier)
        result = data["result", ticker]
        if paid >= D(".90") and result and result[0][1] in ("yes", "no"):
            values["favorite_settled"].append(int(result[0][1] == side) - taker_cost)
        if filled:
            counts["eligible"] += 1
            if result and result[0][1] in ("yes", "no"):
                values["settled"].append(int(result[0][1] == passive) - maker_cost)
        i = bisect_left(books, at + AGE, key=itemgetter(0))
        if i == len(books) or books[i][0] > at + 2 * AGE or not books[i][1]:
            counts["no_later_mid"] += 1
            continue
        end, book = books[i]
        mid = (book[passive][0] + 1 - book[side][0]) / 2
        counts["event_" + event] += 1
        values["maker"].append(mid - maker_cost)
        values["taker"].append(1 - mid - taker_cost)
        if paid >= D(".90"):
            values["favorite"].append(1 - mid - taker_cost)
        if filled:
            values["queued_mid"].append(mid - maker_cost)
            bid, depth = book[passive]
            exit_terms = terms(data, ticker, end)
            if depth >= 1 and exit_terms:
                values["bid_exit"].append(
                    bid - fee(bid, D(".07"), exit_terms[0]) - maker_cost
                )
    return stats, marks


def main():
    if sys.argv[1:] not in ([], ["--by-event"]):
        raise SystemExit("usage: replay.py [--by-event]")
    stats, marks = replay(sys.stdin, by_event=bool(sys.argv[1:]))
    for series in sorted(stats):
        print(series, dict(sorted(stats[series].items())))
        for label in (
            "maker",
            "taker",
            "favorite",
            "favorite_settled",
            "queued_mid",
            "bid_exit",
            "settled",
        ):
            sample = marks[series][label]
            mean = (
                f"{sum(sample) * 100 / len(sample):+.3f} cents"
                if sample
                else "unavailable"
            )
            print(f"  {label}: {len(sample)} {mean}")


if __name__ == "__main__":
    main()
