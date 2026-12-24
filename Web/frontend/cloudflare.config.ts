import { bindings, defineConfig, triggers } from "cf/config";

export default defineConfig({
  worker: {
    name: "nordgen-worker",
    compatibilityDate: "2026-12-17",
    entrypoint: "../worker/src/index.ts",
    cache: {
      enabled: true,
    },
    observability: {
      enabled: true,
    },
    assets: {
      runWorkerFirst: ["/api/*"],
    },
    domains: ["nordgen.selfhoster.win"],
    triggers: [triggers.scheduled({ schedule: "*/5 * * * *" })],
    env: {
      SERVER_SOURCE_URL: bindings.text("https://nordcache.selfhoster.win/api/servers"),
      NORDVPN_CREDENTIALS_URL: bindings.text("https://api.nordvpn.com/v1/users/services/credentials"),
      SYNC_TOKEN: bindings.secret(),
      NORDGEN_KV: bindings.kv({
        id: "5d15ec05539f454c9ddaf338e949954b",
      }),
      API_RATE_LIMITER: bindings.rateLimit({
        namespace: "2708822786",
        simple: {
          limit: 100,
          period: 60,
        },
      }),
      KEY_RATE_LIMITER: bindings.rateLimit({
        namespace: "2708822787",
        simple: {
          limit: 10,
          period: 60,
        },
      }),
      ASSETS: bindings.assets(),
    },
  },
});
