// Numbers and words as the terminal app writes them: dollars, shares,
// percentages and tones. Copied from internal/cli (usd, trimDecimal,
// signedDollars, compact, plainText, wordTone). TestWebPortfolioFixture writes
// Go's answers for a list of inputs to sections/testdata/portfolio.json, and
// money.test.ts expects the same text here.
import type { Tone } from "@/table/pane";

/** known is Go's known(): a number the terminal app can show. */
export const known = (v: number) => Number.isFinite(v);

const decimalText = /^[+-]?(\d+\.?\d*|\.\d+)([eE][+-]?\d+)?$/;

/** decimal reads a decimal string for display; NaN means not reported. */
export function decimal(text: string | undefined): number {
  return text !== undefined && decimalText.test(text) ? Number(text) : NaN;
}

/** fixed writes v with digits decimals as Go's %.Nf does: the exact value of
 * the number is rounded, and an exact tie goes to the even digit, where
 * toFixed rounds it up. */
export function fixed(v: number, digits: number): string {
  if (Number.isNaN(v)) return "NaN";
  if (!Number.isFinite(v)) return v > 0 ? "+Inf" : "-Inf";
  const magnitude = Math.abs(v);
  let text = magnitude.toFixed(digits);
  // toFixed is exact, so a tie shows as a 5 followed by zeros.
  const extra = 25;
  const exact = magnitude.toFixed(Math.min(100, digits + extra));
  const kept = exact.slice(0, exact.length - extra);
  if (/^50*$/.test(exact.slice(exact.length - extra))) {
    const last = Number(kept.replace(".", "").slice(-1));
    if (last % 2 === 0) text = kept.endsWith(".") ? kept.slice(0, -1) : kept;
  }
  return (v < 0 || Object.is(v, -0) ? "-" : "") + text;
}

const grouped = (whole: string) => whole.replace(/\B(?=(\d{3})+$)/g, ",");

/** usd writes a decimal string as dollars and cents; "-" means not reported. */
export function usd(text: string | undefined): string {
  const m = text === undefined ? null : /^([+-]?)(\d+\.?\d*|\.\d+)(?:[eE]([+-]?\d+))?$/.exec(text);
  if (!m) return "-";
  const [intPart, fracPart = ""] = m[2].split(".");
  const exponent = Number(m[3] ?? 0);
  if (Math.abs(exponent) > 1000) return "-";
  const digits = BigInt(intPart + fracPart || "0");
  const scale = fracPart.length - exponent; // the value is digits / 10^scale
  let cents: bigint;
  if (scale <= 2) {
    cents = digits * 10n ** BigInt(2 - scale);
  } else {
    const divisor = 10n ** BigInt(scale - 2);
    cents = digits / divisor;
    if ((digits % divisor) * 2n >= divisor) cents += 1n;
  }
  // As big.Rat's FloatString: a nonzero negative value keeps its sign even
  // when it rounds to nothing.
  const sign = m[1] === "-" && digits !== 0n ? "-" : "";
  const whole = (cents / 100n).toString();
  return `${sign}$${grouped(whole)}.${(cents % 100n).toString().padStart(2, "0")}`;
}

const spaces = /[\t\n\v\f\r \u0085\u00a0\u1680\u2000-\u200a\u2028\u2029\u202f\u205f\u3000]/g;
const dropped = /[\p{Cc}\p{Cf}\uFFFD]/gu;

/** plainText makes outside text safe to show, as words.Plain does. */
export function plainText(s: string | undefined | null): string {
  return (s ?? "").replace(spaces, " ").replace(dropped, "").split(" ").filter(Boolean).join(" ");
}

/** trimDecimal drops the zeros a stored decimal ends with. */
export function trimDecimal(s: string | undefined): string {
  let text = s ?? "";
  if (text.includes(".")) text = text.replace(/0+$/, "").replace(/\.+$/, "");
  return plainText(text);
}

/** signedDollars writes a gain with its sign. */
export function signedDollars(v: number): string {
  if (!known(v)) return "—";
  const text = usd(fixed(v, 2));
  return v >= 0 ? "+" + text : text;
}

/** percent writes a move with its sign. */
export function percent(v: number): string {
  if (!known(v)) return "—";
  if (Math.abs(v) < 0.005) v = 0;
  return `${v < 0 ? "-" : "+"}${fixed(Math.abs(v), 2)}%`;
}

/** percentMove is the move from one price to another. */
export function percentMove(from: number, to: number): number {
  return from <= 0 || to <= 0 || Number.isNaN(from) || Number.isNaN(to) ? NaN : (to / from - 1) * 100;
}

/** compact shortens a number: 1.2K, 3.4M. */
export function compact(v: number): string {
  if (!known(v)) return "—";
  for (const [size, name] of [[1e12, "T"], [1e9, "B"], [1e6, "M"], [1e3, "K"]] as const) {
    if (Math.abs(v) >= size) return fixed(v / size, 1) + name;
  }
  return fixed(v, 0);
}

/** plural counts things: "1 week", "2 weeks". */
export function plural(n: number, name: string): string {
  return `${compact(n)} ${name}${n === 1 ? "" : "s"}`;
}

/** shareText writes a share of the account's equity as a percentage. */
export const shareText = (ratio: number) => `${fixed(ratio * 100, 1)}%`;

/** moveTone colours a gain or a loss. */
export function moveTone(v: number): Tone {
  if (!known(v) || (v > -0.005 && v < 0.005)) return "dim";
  return v > 0 ? "good" : "bad";
}

const wordTones: [Tone, string[]][] = [
  ["good", ["ready", "resolved", "completed", "passed", "pass", "admitted", "active", "current", "filled", "accepted"]],
  ["bad", ["failed", "failure", "error", "rejected", "unavailable", "halted", "blocked"]],
  ["warn", ["open", "degraded", "missed", "warning", "expired", "pending"]],
  ["dim", ["—", "none", "not_configured"]],
];

/** wordTone colours a few words that mean the same in every record. */
export function wordTone(s: string): Tone {
  const word = s.toLowerCase();
  return wordTones.find(([, list]) => list.includes(word))?.[0] ?? "none";
}
