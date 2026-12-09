# web — DeployPanel control plane SPA

Static single-page app served by `dpd` and embedded into the `dpd` binary.
It talks **only** to the REST API in `api/openapi.yaml`. No backend changes are
required; the UI is a thin client over the existing endpoints.

## Framework (ADR-0006 — Accepted)

SvelteKit with `@sveltejs/adapter-static` (Vite). Compiles to a plain HTML/JS/CSS
SPA with no Node server at serve time, so the output embeds cleanly into the
single-file `dpd` binary.

## Build

```
# from repo root (Node.js required)
make website-build
# or: cd web && npm ci && npm run build
```

Output: `web/build/` (static HTML/JS/CSS). `npm run dev` runs Vite on
:5173 and proxies `/v1` to `http://127.0.0.1:8080` (a running `dpd`).

## Pages

- `/` — site list (`GET /v1/sites`) + create-site form (`POST /v1/sites`)
- `/sites/[siteId]` — site detail (`GET /v1/sites/{siteId}`), deployments
  (`GET /v1/sites/{siteId}/deployments`), stats
  (`GET /v1/sites/{siteId}/stats`) and a log stream
  (`GET /v1/sites/{siteId}/logs` via `EventSource`, `follow`/`tail`/`q`)

## API endpoints consumed (all same-origin, `credentials: 'include'`)

| UI feature | Endpoint | Method |
|---|---|---|
| Site list | `/v1/sites` | GET |
| Create site | `/v1/sites` | POST |
| Site detail | `/v1/sites/{siteId}` | GET |
| Deployments | `/v1/sites/{siteId}/deployments` | GET |
| Stats | `/v1/sites/{siteId}/stats` | GET |
| Log stream | `/v1/sites/{siteId}/logs` | GET (SSE) |

Auth: the SPA sends the session cookie (`dp_session`) with every request. A
session is expected to already exist (bootstrapped owner / `dpctl` login); a
login UI is out of scope for v0.1.

## Notes

- IDs are ULIDs; timestamps are RFC 3339 UTC (openapi.yaml conventions).
- `web/build/`, `node_modules/` and `.svelte-kit/` are gitignored; commit
  `package.json`/`package-lock.json` and source only. Embedding `web/build/`
  into `dpd` via `//go:embed` is a follow-up (no Go change in this PR).
