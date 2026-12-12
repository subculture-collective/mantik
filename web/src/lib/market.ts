// The part of the NYSE trading day, copied from PhaseAt in
// internal/exchangecalendar. TestWebPhaseFixture writes Go's answers for
// instants around holidays, closures and clock changes to
// testdata/market-phases.json, and market.test.ts expects the same here.

export type Phase = "closed" | "overnight" | "pre-market" | "regular hours" | "after hours";

// The unscheduled full-day closures, as in Go.
const closures = ["1994-04-27", "2001-09-11", "2001-09-12", "2001-09-13", "2001-09-14", "2004-06-11", "2007-01-02", "2012-10-29", "2012-10-30", "2018-12-05", "2025-01-09"];

const dayMs = 86_400_000;
const utcDate = (y: number, m: number, d: number) => Date.UTC(y, m - 1, d);
const weekday = (day: number) => new Date(day).getUTCDay();
const isoDate = (day: number) => new Date(day).toISOString().slice(0, 10);

function observedHoliday(y: number, m: number, d: number): number {
  const day = utcDate(y, m, d);
  switch (weekday(day)) {
    case 6:
      return day - dayMs;
    case 0:
      return day + dayMs;
  }
  return day;
}

function nthWeekday(y: number, m: number, wd: number, n: number): number {
  const first = utcDate(y, m, 1);
  return first + (((wd - weekday(first) + 7) % 7) + 7 * (n - 1)) * dayMs;
}

function goodFriday(y: number): number {
  const a = y % 19, b = Math.floor(y / 100), c = y % 100;
  const d = Math.floor(b / 4), e = b % 4, f = Math.floor((b + 8) / 25);
  const g = Math.floor((b - f + 1) / 3);
  const h = (19 * a + b - d - g + 15) % 30;
  const i = Math.floor(c / 4), k = c % 4;
  const l = (32 + 2 * e + 2 * i - h - k) % 7;
  const m = Math.floor((a + 11 * h + 22 * l) / 451);
  const n = h + l - 7 * m + 114;
  return utcDate(y, Math.floor(n / 31), (n % 31) + 1) - 2 * dayMs;
}

/** session reports whether day (UTC midnight of a civil date) was a regular
 * session, counting closures dated on or before known. */
function session(day: number, known: string): boolean {
  const wd = weekday(day);
  if (wd === 0 || wd === 6) return false;
  const date = isoDate(day);
  if (date <= known && closures.includes(date)) return false;
  const y = new Date(day).getUTCFullYear();
  const holidays = [
    utcDate(y, 1, 1),
    nthWeekday(y, 2, 1, 3),
    goodFriday(y),
    nthWeekday(y, 6, 1, 1) - 7 * dayMs,
    observedHoliday(y, 7, 4),
    nthWeekday(y, 9, 1, 1),
    nthWeekday(y, 11, 4, 4),
    observedHoliday(y, 12, 25),
  ];
  if (y >= 1998) holidays.push(nthWeekday(y, 1, 1, 3));
  for (const h of holidays) {
    if (day === h || (weekday(h) === 0 && day === h + dayMs)) return false;
  }
  return y < 2022 || day !== observedHoliday(y, 6, 19);
}

const newYork = new Intl.DateTimeFormat("en-US", {
  timeZone: "America/New_York",
  year: "numeric",
  month: "numeric",
  day: "numeric",
  hour: "numeric",
  minute: "numeric",
  hourCycle: "h23",
});

/** phaseAt is the part of the trading day at t. */
export function phaseAt(t: Date): Phase {
  const parts = Object.fromEntries(newYork.formatToParts(t).map((p) => [p.type, p.value]));
  const day = utcDate(Number(parts.year), Number(parts.month), Number(parts.day));
  const minute = Number(parts.hour) * 60 + Number(parts.minute);
  const known = isoDate(day);
  if (minute >= 21 * 60) return session(day + dayMs, known) ? "overnight" : "closed";
  if (minute >= 20 * 60 || !session(day, known)) return "closed";
  if (minute < 4 * 60) return "overnight";
  if (minute < 9 * 60 + 30) return "pre-market";
  if (minute < 16 * 60) return "regular hours";
  return "after hours";
}
