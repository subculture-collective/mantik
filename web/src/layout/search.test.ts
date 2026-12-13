import { describe, expect, it } from "vitest";
import { parseSearch, stringifySearch, tableView } from "./search";

const roundTrip = (s: string) => stringifySearch({ ...tableView(parseSearch(s)) });

describe("search", () => {
  it("keeps a view through the URL", () => {
    expect(roundTrip("?q=bluesky%20posts&sort=last&desc=1&row=book%3Aevidence25-book-2%2Fprotective_monitoring")).toBe(
      "?q=bluesky+posts&sort=last&desc=1&row=book%3Aevidence25-book-2%2Fprotective_monitoring",
    );
    expect(tableView(parseSearch("?q=bluesky+posts&row=book%3Ab%2Fc"))).toEqual({ q: "bluesky posts", row: "book:b/c" });
  });

  it("writes the keys in one order and leaves out empty ones", () => {
    expect(roundTrip("?row=r&desc=1&sort=state&q=x")).toBe("?q=x&sort=state&desc=1&row=r");
    expect(roundTrip("?q=&sort=&row=")).toBe("");
    expect(roundTrip("")).toBe("");
  });

  it("keeps the paper book, after the row", () => {
    expect(roundTrip("?book=evidence25-book-2&q=spy")).toBe("?q=spy&book=evidence25-book-2");
    expect(tableView(parseSearch("?book=trial%20book&row=fill-1"))).toEqual({ row: "fill-1", book: "trial book" });
    expect(roundTrip("?book=")).toBe("");
  });

  it("drops desc without a sort and anything it does not know", () => {
    expect(tableView(parseSearch("?desc=1&page=2"))).toEqual({});
    expect(tableView(parseSearch("?sort=state&desc=yes"))).toEqual({ sort: "state" });
  });

  it("keeps row keys that look like numbers or JSON as text", () => {
    expect(tableView(parseSearch("?row=123"))).toEqual({ row: "123" });
    expect(stringifySearch({ row: "123" })).toBe("?row=123");
    expect(tableView(parseSearch('?q=%22x%22'))).toEqual({ q: '"x"' });
  });
});
