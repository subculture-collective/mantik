import { describe, expect, it } from "vitest";
import expected from "@/sections/testdata/portfolio.json";
import { compact, decimal, fixed, moveTone, plainText, plural, shareText, signedDollars, trimDecimal, usd, wordTone } from "./money";

// Go writes NaN as null.
const number = (v: number | null) => (v === null ? NaN : v);

describe("money, as the terminal app writes it", () => {
  it("writes dollars", () => {
    for (const [input, want] of expected.money.usd) expect(usd(input as string), `usd(${JSON.stringify(input)})`).toBe(want);
  });

  it("writes gains with their sign", () => {
    for (const [input, want] of expected.money.signedDollars) expect(signedDollars(number(input as number | null)), `signedDollars(${input})`).toBe(want);
  });

  it("trims decimals", () => {
    for (const [input, want] of expected.money.trimDecimal) expect(trimDecimal(input as string), `trimDecimal(${JSON.stringify(input)})`).toBe(want);
  });

  it("shortens numbers", () => {
    for (const [input, want] of expected.money.compact) expect(compact(number(input as number | null)), `compact(${input})`).toBe(want);
  });

  it("writes shares of the equity", () => {
    for (const [input, want] of expected.money.share) expect(shareText(number(input as number | null)), `shareText(${input})`).toBe(want);
  });
});

describe("fixed", () => {
  it("rounds an exact tie to the even digit, as Go does, and anything else as toFixed does", () => {
    expect(fixed(0.125, 2)).toBe("0.12");
    expect(fixed(0.375, 2)).toBe("0.38");
    expect(fixed(2.5, 0)).toBe("2");
    expect(fixed(3.5, 0)).toBe("4");
    expect(fixed(1.005, 2)).toBe("1.00"); // really 1.00499999999999989…
    expect(fixed(-0.125, 2)).toBe("-0.12");
    expect(fixed(100, 2)).toBe("100.00");
  });
  it("writes the values that are not numbers as Go does", () => {
    expect(fixed(NaN, 1)).toBe("NaN");
    expect(fixed(Infinity, 1)).toBe("+Inf");
    expect(fixed(-Infinity, 1)).toBe("-Inf");
  });
});

describe("small helpers", () => {
  it("reads decimals, and says NaN for anything else", () => {
    expect(decimal("612.34")).toBe(612.34);
    expect(decimal("-1e3")).toBe(-1000);
    expect(decimal("")).toBeNaN();
    expect(decimal("n/a")).toBeNaN();
    expect(decimal(undefined)).toBeNaN();
  });
  it("cleans outside text like words.Plain", () => {
    expect(plainText("a\tb\n\u001b[31mc\u202e  d")).toBe("a b [31mc d");
    expect(plainText(undefined)).toBe("");
  });
  it("counts things", () => {
    expect(plural(1, "week")).toBe("1 week");
    expect(plural(2, "week")).toBe("2 weeks");
  });
  it("tones moves and words", () => {
    expect(moveTone(0.004)).toBe("dim");
    expect(moveTone(NaN)).toBe("dim");
    expect(moveTone(1)).toBe("good");
    expect(moveTone(-1)).toBe("bad");
    expect(wordTone("FILLED")).toBe("good");
    expect(wordTone("rejected")).toBe("bad");
    expect(wordTone("pending")).toBe("warn");
    expect(wordTone("canceled")).toBe("none");
    expect(wordTone("—")).toBe("dim");
  });
});
