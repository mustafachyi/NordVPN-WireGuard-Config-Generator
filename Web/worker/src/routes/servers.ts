import { Hono } from "hono";
import { cors } from "hono/cors";
import { SERVER_CACHE_MAX_AGE_SECONDS } from "../constants";
import { apiRateLimit } from "../middleware/rate-limit";
import { matchesIfNoneMatch } from "../services/http";
import {
  getServerCache,
  type ServerCacheState,
} from "../services/server-cache";

const serversRoute = new Hono<{ Bindings: Env }>();

serversRoute.use("*", cors({
  origin: "*",
  allowMethods: ["GET", "HEAD", "OPTIONS"],
  allowHeaders: ["If-None-Match"],
  exposeHeaders: ["ETag", "Retry-After"],
  maxAge: 86_400,
}));

serversRoute.get(
  "/",
  apiRateLimit("API_RATE_LIMITER", "servers"),
  async (context) => {
    if (new URL(context.req.url).search) {
      return context.json({ error: "Query parameters are not supported" }, 400);
    }

    let state: ServerCacheState;

    try {
      state = await getServerCache(context.env);
    } catch (error) {
      console.error({
        event: "server_cache_unavailable",
        error: error instanceof Error ? error.message : String(error),
      });
      return context.json({ error: "Server data unavailable" }, 503);
    }

    const headers = createCatalogHeaders(state.etag);
    const unchanged = matchesIfNoneMatch(context.req.header("if-none-match"), state.etag);
    if (unchanged || context.req.method === "HEAD") {
      if (state.body instanceof ReadableStream) await state.body.cancel();
      return new Response(null, { status: unchanged ? 304 : 200, headers });
    }

    return new Response(state.body, { headers });
  },
);

function createCatalogHeaders(etag: string): Headers {
  return new Headers({
    "Cache-Control": `public, max-age=${SERVER_CACHE_MAX_AGE_SECONDS}, stale-while-revalidate=60, stale-if-error=86400`,
    "Content-Type": "application/json; charset=utf-8",
    ETag: etag,
    "X-Content-Type-Options": "nosniff",
  });
}

export { serversRoute };
