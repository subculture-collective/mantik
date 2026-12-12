import { afterEach, describe, expect, it, vi } from "vitest";
import { browser, readService, ServiceError } from "./api";

function answer(status: number, body: unknown) {
  vi.stubGlobal("fetch", vi.fn(async () => new Response(JSON.stringify(body), { status, headers: { "Content-Type": "application/json" } })));
}

describe("readService", () => {
  afterEach(() => {
    vi.unstubAllGlobals();
    vi.restoreAllMocks();
  });

  it("returns the answer", async () => {
    answer(200, { ok: 1 });
    await expect(readService("/v1/operations")).resolves.toEqual({ ok: 1 });
    expect(vi.mocked(fetch).mock.calls[0][0]).toBe("/v1/operations");
  });

  it("sends the browser to the sign-in page when the session has ended", async () => {
    const signIn = vi.spyOn(browser, "signIn").mockImplementation(() => {});
    answer(401, { error: "sign in first", code: "sign_in_required" });
    await expect(readService("/v1/operations")).rejects.toThrow(ServiceError);
    expect(signIn).toHaveBeenCalledOnce();
  });

  it("does not leave the page when the service refuses the token", async () => {
    const signIn = vi.spyOn(browser, "signIn").mockImplementation(() => {});
    answer(401, { error: "unauthorized", code: "unauthorized" });
    await expect(readService("/v1/operations")).rejects.toThrow("The Mantik service refused mantik web.");
    expect(signIn).not.toHaveBeenCalled();
  });

  it("words failures as the terminal app does", async () => {
    answer(502, { error: "cannot reach the Mantik service", code: "service_unreachable" });
    await expect(readService("/v1/x")).rejects.toThrow("The Mantik service cannot be reached.");
    answer(404, {});
    await expect(readService("/v1/x")).rejects.toThrow("The running Mantik service does not offer this.");
    answer(409, { error: "book changed", code: "conflict" });
    await expect(readService("/v1/x")).rejects.toThrow("The Mantik service said: book changed");
    answer(500, "oops");
    await expect(readService("/v1/x")).rejects.toThrow("The Mantik service failed with HTTP status 500.");
  });

  it("says when mantik web cannot be reached", async () => {
    vi.stubGlobal("fetch", vi.fn(async () => Promise.reject(new TypeError("Failed to fetch"))));
    await expect(readService("/v1/x")).rejects.toThrow("mantik web cannot be reached.");
  });
});
