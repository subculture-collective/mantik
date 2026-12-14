"""Offline release exclusions. Input books are same-contract observations."""

from datetime import datetime, time, timedelta, timezone, date
from zoneinfo import ZoneInfo

NY = ZoneInfo("America/New_York")
WINDOW = timedelta(minutes=15)


def advance_clock(official_date):
    if official_date < date(2026, 12, 3):
        return None
    return datetime.combine(official_date, time(8, 30), NY).astimezone(timezone.utc)


def depth(release, receipt, close, books):
    """Return displayed contracts at the old ask or better, or None for no pair.

    Pass only confirmed public release times. Supply every snapshot as
    (observation time, ask, size), using None for a missing side.
    """
    if release is None or receipt is None or receipt < release:
        return None
    decision = receipt + timedelta(seconds=1)
    if decision >= close or decision > release + WINDOW:
        return None
    prior = None
    for at, ask, size in sorted(books, key=lambda row: row[0]):
        if at < release - WINDOW:
            continue
        if at < release:
            prior = ask if size and size >= 1 else None
            continue
        if prior is None or ask is None or ask > prior or not size or size < 1:
            return None
        if at >= decision:
            if at < close and at <= decision + timedelta(seconds=5):
                return size
            return None
    return None
