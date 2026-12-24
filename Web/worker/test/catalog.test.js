import { afterEach, expect, test } from "bun:test";
import worker from "../src/index.ts";
import { app } from "../src/app.ts";
import { SERVER_CACHE_KEY } from "../src/constants.ts";
import { refreshServerCache } from "../src/services/server-cache.ts";

const originalFetch = globalThis.fetch;
const url = "https://app.test/api/servers";
const catalog = JSON.stringify(["A".repeat(43), [["Test", "us", [["City", 0, 1, 128, 1]]]]]);
const sourceTag = 'W/"source"';

afterEach(() => {
  globalThis.fetch = originalFetch;
});

function fixture() {
  let saved;
  let writes = 0;
  let cancellations = 0;
  const env = {
    SERVER_SOURCE_URL: "https://source.test/api/servers",
    API_RATE_LIMITER: { limit: async () => ({ success: true }) },
    NORDGEN_KV: {
      async getWithMetadata(key, type) {
        expect(key).toBe(SERVER_CACHE_KEY);
        expect(type).toBe("stream");
        if (!saved) return { value: null, metadata: null };
        const bytes = saved.bytes;
        const value = new ReadableStream({
          pull(controller) {
            controller.enqueue(bytes);
            controller.close();
          },
          cancel() { cancellations++; },
        }, { highWaterMark: 0 });
        return { value, metadata: saved.metadata };
      },
      async put(key, bytes, { metadata }) {
        expect(key).toBe(SERVER_CACHE_KEY);
        saved = { bytes, metadata };
        writes++;
      },
    },
  };
  return {
    env,
    get writes() { return writes; },
    get cancellations() { return cancellations; },
  };
}

test("cold fill, cached stream, HEAD, validator list and refresh reuse a single snapshot", async () => {
  const store = fixture();
  let calls = 0;
  globalThis.fetch = async (_, { headers }) => {
    calls++;
    if (calls === 1) return new Response(catalog, { headers: { ETag: sourceTag } });
    expect(headers.get("If-None-Match")).toBe(sourceTag);
    return new Response(null, { status: 304 });
  };

  const request = options => app.request(url, options, store.env);
  const first = await request();
  expect(await first.text()).toBe(catalog);
  const etag = first.headers.get("etag");
  expect(etag).toMatch(/^W\/"sha256-[\w-]{43}"$/);
  expect(first.headers.get("access-control-allow-origin")).toBe("*");
  expect(first.headers.get("cache-control")).toContain("max-age=300");
  expect(await (await request({ headers: { "If-None-Match": '"opaque,*,tag"' } })).text()).toBe(catalog);
  const head = await request({ method: "HEAD" });
  expect(head.status).toBe(200);
  expect(await head.text()).toBe("");
  const hit = await request({ headers: { "If-None-Match": '"other", ' + etag.slice(2) } });
  expect(hit.status).toBe(304);
  expect(await hit.text()).toBe("");
  expect(hit.headers.get("etag")).toBe(etag);
  expect(calls).toBe(1);
  await refreshServerCache(store.env);
  expect(calls).toBe(2);
  expect(store.cancellations).toBe(3);
  expect(store.writes).toBe(1);
});

test("invalid or partial upstream responses cannot replace a working snapshot", async () => {
  const store = fixture();
  globalThis.fetch = async () => new Response(catalog);
  await refreshServerCache(store.env);
  await refreshServerCache(store.env);
  for (const [body, status] of [
    [catalog, 206],
    [catalog.replace("128,1", "128,-1"), 200],
    [catalog.replace("128,1", "-128,1"), 200],
    ["[]", 200],
    ["{", 200],
    [new Uint8Array([255]), 200],
  ]) {
    globalThis.fetch = async () => new Response(body, { status });
    await expect(refreshServerCache(store.env)).rejects.toThrow();
  }
  expect(store.writes).toBe(1);
  expect(await (await app.request(url, {}, store.env)).text()).toBe(catalog);
});

test("a rejected KV write still serves validated data on a cold read but fails a refresh", async () => {
  const { env } = fixture();
  globalThis.fetch = async () => new Response(catalog);
  env.NORDGEN_KV.put = async () => { throw new Error("KV write limit"); };
  const response = await app.request(url, {}, env);
  expect(response.status).toBe(200);
  expect(await response.text()).toBe(catalog);
  await expect(refreshServerCache(env)).rejects.toThrow("KV write limit");
});

test("failed scheduled refreshes reject and preserve the last catalogue", async () => {
  const store = fixture();
  globalThis.fetch = async () => new Response(catalog);
  await worker.scheduled({}, store.env);
  globalThis.fetch = async () => new Response(null, { status: 503 });
  await expect(worker.scheduled({}, store.env)).rejects.toThrow("503");
  expect(store.writes).toBe(1);
  expect(await (await app.request(url, {}, store.env)).text()).toBe(catalog);
});

test("preflight, query rejection, rate limiting and unauthenticated sync avoid fetch", async () => {
  const { env } = fixture();
  let calls = 0;
  globalThis.fetch = async () => { calls++; throw new Error("unexpected request"); };
  expect((await app.request(url, { method: "OPTIONS" }, env)).status).toBe(204);
  expect((await app.request(url + "?q=1", {}, env)).status).toBe(400);
  env.API_RATE_LIMITER.limit = async () => ({ success: false });
  const denied = await app.request(url, {}, env);
  expect(denied.status).toBe(429);
  expect(denied.headers.get("Retry-After")).toBe("60");
  expect(denied.headers.get("Cache-Control")).toBe("no-store");
  expect((await app.request("https://app.test/api/sync", { method: "POST" }, env)).status).toBe(401);
  expect(calls).toBe(0);
});

test("the Worker serves assets and scheduled updates populate the API cache", async () => {
  const store = fixture();
  const env = {
    ...store.env,
    ASSETS: { fetch: async request => new Response(new URL(request.url).pathname) },
  };
  let calls = 0;
  globalThis.fetch = async input => {
    expect(input).toBe(env.SERVER_SOURCE_URL);
    calls++;
    return new Response(catalog);
  };

  const asset = await worker.fetch(new Request("https://app.test/favicon.svg"), env, {});
  expect(await asset.text()).toBe("/favicon.svg");
  expect(calls).toBe(0);
  await worker.scheduled({}, env);
  expect(store.writes).toBe(1);
  const response = await worker.fetch(new Request(url), env, {});
  expect(response.status).toBe(200);
  expect(await response.text()).toBe(catalog);
  expect(calls).toBe(1);
});
