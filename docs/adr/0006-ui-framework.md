# ADR-0006: Web UI framework

Status: Accepted

## Context
The UI is a static SPA served by the control plane (`dpd`) and must stay light. Candidates were SvelteKit (static adapter), SolidJS and React with Vite. The Sites, deployments and logs contracts in `api/openapi.yaml` are now stable enough to build against, and `internal/api/sites.go` implements `/v1/sites` CRUD plus `/v1/sites/{siteId}/logs` (SSE) and `/v1/sites/{siteId}/stats`.

## Decision
SvelteKit with the static adapter (`@sveltejs/adapter-static`), Vite-powered, authored in JavaScript (no TypeScript build step).

Rationale:
- Smallest client footprint of the candidates; compiles to a plain HTML/JS/CSS SPA with no Node server required at serve time.
- Static output embeds cleanly into the `dpd` single binary (single-file deploy goal, ADR-0001); embedded via `//go:embed web/build` in the root `deploypanel` package and mounted by `cmd/dpd` (`deploypanel.WebUIHandler`).
- File-based routing and Svelte 5 runes keep the v0.1 surface small: site list, create form, site detail, deployments, log stream, stats.
- The Vite dev server proxies `/v1` to `http://127.0.0.1:8080` during development.

## Consequences
- Requires Node.js + npm to build (`make website-build`); static output goes to `web/build`.
- The SPA talks only to the REST API in `api/openapi.yaml`; no backend changes are needed.
- Same-origin session cookie (`dp_session`) is sent with requests (`credentials: 'include'`); the v0.1 login UI (`/login`, `POST /v1/auth/login`, `GET /v1/me`, `POST /v1/auth/logout`) restores or creates the session.
- Blocks nothing in v0.1 because the CLI and API come first.
