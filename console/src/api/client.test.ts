import { afterEach, expect, test, vi } from "vitest";
import { api, body, leave, Refusal } from "./client";

const answer = (response: () => Response | Promise<Response>) => vi.stubGlobal("fetch", vi.fn(response));
const ask = () => body(api.GET("/api/v1/me"));

afterEach(() => vi.unstubAllGlobals());

test("a refusal keeps the API's words and fields", async () => {
  const error = { code: "invalid", message: "storage is 1 byte; give 1Gi or more", fields: [{ field: "storage", message: "too small" }] };
  answer(() => Response.json({ error }, { status: 422 }));
  await expect(ask()).rejects.toMatchObject({ status: 422, ...error });
});

test("an answer from something in between is not shown as it is", async () => {
  answer(() => new Response("<html>502 Bad Gateway</html>", { status: 502 }));
  await expect(ask()).rejects.toThrow(/your databases are not affected/);
  answer(() => Promise.reject(new TypeError("Failed to fetch")));
  await expect(ask()).rejects.toBeInstanceOf(Refusal);
});

test("a session that has ended leads to the sign-in, and back to the same page", async () => {
  const to = vi.spyOn(leave, "to").mockImplementation(() => undefined);
  window.history.pushState({}, "", "/projects/shop?q=a");
  answer(() => Response.json({ error: { code: "unauthenticated", message: "no" } }, { status: 401 }));
  const all = await Promise.allSettled([ask(), ask(), ask()]);
  expect(all.map(({ status }) => status)).toEqual(["rejected", "rejected", "rejected"]);
  expect(to).toHaveBeenCalledExactlyOnceWith("/api/auth/sign-in?to=%2Fprojects%2Fshop%3Fq%3Da");
});

test("an answer that breaks off is no answer, which is asked for again", async () => {
  answer(() => new Response(new ReadableStream({ start: (stream) => stream.error(new TypeError("network error")) }), { headers: { "Content-Type": "application/json" } }));
  await expect(ask()).rejects.toMatchObject({ status: 0, message: expect.stringContaining("no usable answer") as string });
});
