import { expect, it } from "vitest";
import gateListingJson from "./testdata/gate-listing.json";
import theoryOutcomesJson from "./testdata/theory-outcomes.json";
import type { storage, theory } from "./types.gen";

// The JSON files are real Go values marshalled by encoding/json; a Go test
// (scripts/webtypes/fixture_test.go) keeps them current. These assignments are
// checked by `pnpm typecheck`: they fail to compile when a generated type
// disagrees with what the service sends.

it("types a nil slice, a nil pointer, a raw message and a time as sent", () => {
  const listing: storage.GateListing = gateListingJson;
  expect(listing.assets).toBeNull();
  expect(listing.decision).toBeNull();
  expect(listing.spec).toEqual({ window: 20, long_only: true });
  expect(listing.declared_at).toBe("2026-12-12T20:44:00.123456789Z");
});

it("types an embedded struct as flattened into its parent", () => {
  const outcomes: theory.Outcomes = theoryOutcomesJson;
  const row: theory.OutcomeRow | undefined = outcomes.kinds?.[0];
  expect(row?.tried).toBe(3);
  expect(outcomes.signals).toBeNull();
});
