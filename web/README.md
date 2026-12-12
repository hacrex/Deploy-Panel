# web — DeployPanel control plane SPA

Static single-page app served by `dpd` and embedded into the `dpd` binary.
It talks **only** to the REST API in `api/openapi.yaml`. No backend changes are
required; the UI is a thin client over the existing endpoints.

## Framework (ADR-0006 — Accepted)

SvelteKit with `@sveltejs/adapter-static` (Vite). Compiles to a plain HTML/JS/CSS
SPA with no Node server at serve time, so the output embeds cleanly into the
single-file `dpd` binary (`//go:embed web/build` in the root `deploypanel`
package, mounted by `cmd/dpd` via `deploypanel.WebUIHandler`).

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
- `/login` — session login (`POST /v1/auth/login`); redirects to `/` when a
  session already exists (`GET /v1/me`)
- `/sites/[siteId]` — site detail (`GET /v1/sites/{siteId}`), deployments
  (`GET /v1/sites/{siteId}/deployments` + `POST .../deployments` to trigger),
  stats (`GET /v1/sites/{siteId}/stats`) and a log stream
  (`GET /v1/sites/{siteId}/logs` via `EventSource`, `follow`/`tail`/`q`).
  Site soft-delete via `DELETE /v1/sites/{siteId}`.

## API endpoints consumed (all same-origin, `credentials: 'include'`)

| UI feature | Endpoint | Method |
|---|---|---|
| Session status | `/v1/me` | GET |
| Log in | `/v1/auth/login` | POST |
| Log out | `/v1/auth/logout` | POST |
| Site list | `/v1/sites` | GET |
| Create site | `/v1/sites` | POST |
| Site detail | `/v1/sites/{siteId}` | GET |
| Delete site | `/v1/sites/{siteId}` | DELETE |
| Deployments | `/v1/sites/{siteId}/deployments` | GET |
| Trigger deployment | `/v1/sites/{siteId}/deployments` | POST |
| Stats | `/v1/sites/{siteId}/stats` | GET |
| Log stream | `/v1/sites/{siteId}/logs` | GET (SSE) |

Auth: the SPA sends the session cookie (`dp_session`) with every request.
`GET /v1/me` is used on app load to restore the session; a 401 shows the
sign-in button. Log out POSTs to `/v1/auth/logout` and clears the local
session. A session is expected to already exist (bootstrapped owner via
`dpd admin create` / `DP_BOOTSTRAP_*`); the login UI is the v0.1 entry point.

## Notes

- IDs are ULIDs; timestamps are RFC 3339 UTC (openapi.yaml conventions).
- `web/build/`, `node_modules/` and `.svelte-kit/` are gitignored; commit
  `package.json`/`package-lock.json` and source only.
- `GET /v1/sites/{siteId}/stats` is implemented by `dpd` (obs service) and
  was missing from `api/openapi.yaml`; the contract was added alongside this
  UI work so the SPA consumes only documented endpoints.
- `DELETE /v1/sites/{siteId}` and `POST /v1/sites/{siteId}/deployments`
  are wired from the UI with confirmation and loading states.
