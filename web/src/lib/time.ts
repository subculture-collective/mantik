// Times as the terminal app writes them (internal/cli/tui_style.go), in the
// browser's own time zone.

const months = ["Jan", "Feb", "Mar", "Apr", "May", "Jun", "Jul", "Aug", "Sep", "Oct", "Nov", "Dec"];
const two = (n: number) => String(n).padStart(2, "0");

/** clock writes 15:04:05. */
export function clock(t: Date): string {
  return `${two(t.getHours())}:${two(t.getMinutes())}:${two(t.getSeconds())}`;
}

/** shortTime omits what the reader already knows, like Go's shortTime. */
export function shortTime(t: Date, now: Date = new Date()): string {
  if (Number.isNaN(t.getTime()) || t.getFullYear() < 1900) {
    return "—";
  }
  if (t.getFullYear() === now.getFullYear() && t.getMonth() === now.getMonth() && t.getDate() === now.getDate()) {
    return clock(t);
  }
  if (t.getFullYear() === now.getFullYear()) {
    return `${t.getDate()} ${months[t.getMonth()]} ${two(t.getHours())}:${two(t.getMinutes())}`;
  }
  return `${t.getDate()} ${months[t.getMonth()]} ${t.getFullYear()}`;
}

/** longDate writes 2 Jan 2006. */
export function longDate(t: Date): string {
  return `${t.getDate()} ${months[t.getMonth()]} ${t.getFullYear()}`;
}

/** longTime writes 2 Jan 2006 15:04:05, as a record's time is shown. */
export function longTime(t: Date): string {
  return `${t.getDate()} ${months[t.getMonth()]} ${t.getFullYear()} ${clock(t)}`;
}

/** ago says how long ago something happened, like Go's ago. */
export function ago(ms: number): string {
  const s = Math.floor(ms / 1000);
  if (s < 2) return "just now";
  if (s < 60) return `${s}s ago`;
  if (s < 3600) return `${Math.floor(s / 60)}m ago`;
  if (s < 48 * 3600) return `${Math.floor(s / 3600)}h ago`;
  const days = Math.floor(s / 86400);
  return `${days} day${days === 1 ? "" : "s"} ago`;
}

/** unixSeconds is Go's time.Unix() for an RFC 3339 time. */
export function unixSeconds(iso: string): number {
  return Math.floor(Date.parse(iso) / 1000);
}
