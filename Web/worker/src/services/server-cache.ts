import {
  SERVER_CACHE_KEY,
  SERVER_SOURCE_MAX_BYTES,
  UPSTREAM_TIMEOUT_MS,
} from "../constants";
import { validateCatalog } from "../../../shared/catalog";
import {
  fetchWithTimeout,
  readResponseBytes,
} from "./http";

interface ServerCacheMetadata {
  etag?: string;
  sourceEtag?: string;
  version?: string;
}

interface CachedCatalog {
  etag: string;
  sourceEtag: string | null;
  body: ReadableStream;
}

export interface ServerCacheState {
  etag: string;
  body: ReadableStream | Uint8Array;
}

async function readCatalog(env: Env): Promise<CachedCatalog | null> {
  const { value, metadata } = await env.NORDGEN_KV.getWithMetadata<ServerCacheMetadata>(
    SERVER_CACHE_KEY,
    "stream",
  );
  if (!value) return null;

  const etag = normalizeEtag(metadata?.etag ?? metadata?.version);
  if (!etag) {
    await value.cancel();
    return null;
  }

  return { etag, sourceEtag: normalizeEtag(metadata?.sourceEtag), body: value };
}

export async function getServerCache(env: Env): Promise<ServerCacheState> {
  const state = await readCatalog(env) ?? await fetchCatalog(env, null, "read");
  if (!state) throw new Error("Server source returned 304 without a cached catalog");
  return state;
}

export async function refreshServerCache(env: Env): Promise<void> {
  const previous = await readCatalog(env);
  await previous?.body.cancel();
  await fetchCatalog(env, previous, "refresh");
}

async function fetchCatalog(
  env: Env,
  previousState: CachedCatalog | null,
  operation: "read" | "refresh",
): Promise<ServerCacheState | null> {
  const headers = new Headers({
    Accept: "application/json",
  });
  const sourceValidator = previousState?.sourceEtag ?? previousState?.etag;
  if (sourceValidator) {
    headers.set("If-None-Match", sourceValidator);
  }

  const state = await fetchWithTimeout(
    env.SERVER_SOURCE_URL,
    { headers },
    UPSTREAM_TIMEOUT_MS,
    async (response) => {
      if (response.status === 304) {
        if (previousState) {
          return null;
        }
        throw new Error("Server source returned 304 without a cached catalog");
      }

      if (response.status !== 200) {
        await response.body?.cancel();
        throw new Error(`Server source returned HTTP ${response.status}`);
      }

      const body = await readResponseBytes(response, SERVER_SOURCE_MAX_BYTES);
      const json = new TextDecoder("utf-8", { fatal: true }).decode(body);
      validateCatalog(JSON.parse(json));

      return {
        etag: await createContentEtag(body),
        sourceEtag: normalizeEtag(response.headers.get("etag")),
        body,
      };
    },
  );

  if (!state) return null;
  if (
    previousState
    && previousState.etag === state.etag
    && previousState.sourceEtag === state.sourceEtag
  ) {
    return state;
  }

  const metadata: ServerCacheMetadata = {
    etag: state.etag,
  };
  if (state.sourceEtag) {
    metadata.sourceEtag = state.sourceEtag;
  }

  try {
    await env.NORDGEN_KV.put(SERVER_CACHE_KEY, state.body, { metadata });
  } catch (error) {
    if (operation === "refresh") throw error;
    console.error({
      event: "catalog_cache_write_failed",
      error: error instanceof Error ? error.message : String(error),
    });
  }
  return state;
}

async function createContentEtag(value: Uint8Array): Promise<string> {
  const digest = await crypto.subtle.digest("SHA-256", value);
  const token = btoa(
    String.fromCharCode(...new Uint8Array(digest)),
  )
    .replaceAll("+", "-")
    .replaceAll("/", "_")
    .replace(/=+$/, "");

  return `W/"sha256-${token}"`;
}

function normalizeEtag(value: string | null | undefined): string | null {
  if (typeof value !== "string" || /[\x00-\x1f\x7f]/.test(value)) {
    return null;
  }

  const trimmed = value.trim();
  if (/^(?:W\/)?"[^"\\]*"$/.test(trimmed)) {
    return trimmed;
  }

  const token = trimmed.replace(/["\\]/g, "");
  return token ? `"${token}"` : null;
}
