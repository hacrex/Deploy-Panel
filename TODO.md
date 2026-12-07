# TODO

Working list derived from the architecture review. P0 is done; P1 is partially done
(Site service and API landed, agent/runtime/proxy/jobs remain).

Legend: `[ ]` open · `[x]` done · `P0` blocks usable product · `P1` v0.1 · `P2` later · `P3` cleanup

---

## P0 — Make the implemented slice correct and usable (done)

### Bootstrap

- [x] First-admin bootstrap: `dpd admin create` and `DP_BOOTSTRAP_EMAIL`/`DP_BOOTSTRAP_PASSWORD` on first start.
- [x] Create a default team plus an `owner` membership in the same transaction as the first admin.
- [x] Test: fresh DB → bootstrap → login → `GET /v1/me` (real SQLite, CGO build tag).

### Auth security

- [x] Enforce the login limiter *before* bcrypt, with `ErrRateLimited`/`RateLimitedError`.
- [x] Map lockout to `429` with `Retry-After`; `Limiter.Record` results are no longer discarded.
- [x] Evict expired limiter entries when the map grows (`pruneEvery`).
- [x] `TestRateLimitLockout` asserts blocking; added cross-IP isolation test.
- [x] API token NULL handling: real `NULL` for `team_id`/`expires_at`; parse with `NullString`; regression test.
- [x] Internal errors are logged server-side and never returned to clients.
- [x] `requireAuth` has a `default` case and fails closed.
- [x] Disabled accounts return the same `401 invalid_credentials` as bad credentials.
- [x] Non-empty `totp` is rejected with `mfa_not_supported` instead of ignored.

### HTTP hardening

- [x] 1 MiB `MaxBytesReader` on every request body.
- [x] Panic-recovery middleware logging the panic and returning a generic 500.
- [x] `X-Content-Type-Options`, `X-Frame-Options`, `Referrer-Policy` headers.
- [x] `ReadTimeout` 30s and `IdleTimeout` 2m on the server.
- [x] Trusted-proxy support (`DP_TRUSTED_PROXIES`) for `X-Forwarded-For`/`X-Real-IP`.
- [x] `clearSessionCookie` mirrors the `Secure` flag; `DP_SESSION_INSECURE` documented.

### Health contract

- [x] Real version passed from `cmd/dpd` into `api.New`.
- [x] `/healthz` pings the DB with a 2s timeout and returns `503 degraded` on failure.
- [x] Dead `meResponse.PasswordHash` removed.

### Data model

- [x] `site_domains` uniqueness is `(hostname, path_prefix)`; partial unique index for one primary domain.
- [x] `alert_rules.channels` removed from `0001`; `0002` no longer needs `ALTER TABLE ... DROP COLUMN`.
- [x] `schema_check.py` rejects `DROP COLUMN` and the migrations still apply cleanly (42 tables).

### Found while fixing P0

- [x] TEXT timestamps are parsed explicitly instead of scanned into `time.Time` (go-sqlite3 only converts DATE/DATETIME/TIMESTAMP columns).

---

## P1 — v0.1 critical path

### Platform wiring

- [x] Apply `DP_LOG_LEVEL` through `internal/logging` (slog) in `cmd/dpd` and the API.
- [x] Validate `DP_MODULES` against the compiled registry; unknown modules fail fast.
- [x] Mark `DP_PUBLIC_URL` and `DP_AGENT_LISTEN` as parsed-but-not-wired in `docs/CONFIG.md`.
- [ ] Implement log/metric TTL pruning for `DP_LOG_TTL` / `DP_METRIC_TTL`.

### Site service and persistence

- [x] `site.Store` (CRUD, list/filter, domains, soft delete, nullable columns).
- [x] `site.Service` with validation, authorization, revision bumps and state rules.
- [x] `/v1/sites` list/create/get/update/delete routes with OpenAPI-conformant errors and cursors.
- [x] Shared `internal/id` ULID package; IAM uses it.
- [x] CGO-guarded SQLite test for the Site store (real schema, nullable columns, TEXT timestamps, unique constraints, soft delete).
- [ ] Audit writes and event emission on Site mutations.
- [ ] Domain management routes (add/remove/primary).

### Agent and runtime

- [ ] Implement `cmd/dp-agent`: enrollment token, mTLS stream, reconnect/backoff, job receive/ack.
- [ ] Control-plane agent registry, signed job issuance, job signer keys.
- [ ] `runtime.DockerDriver` `Apply`/`Remove` (pull, create, start, health, stop, remove).
- [ ] Job allowlists and idempotency enforcement on the agent.
- [ ] Keep the Docker socket confined to the agent.

### Proxy (Caddy)

- [ ] `proxy.CaddyDriver` against the Caddy admin API (atomic load, last-known-good rollback).
- [ ] Bind the Caddy admin API to loopback or a Unix socket.
- [ ] Define and test the route model: host, path prefix, TLS mode, redirect, static root, headers, upstream, precedence.
- [ ] Persist Caddy data (certs); document HTTP-01 vs DNS-01 and wildcards.
- [ ] Validate config before applying; keep the previous config on failure.
- [ ] Scoped per-site snippets only; no global template footgun.
- [ ] ADR-0008: Caddy vs NGINX (CapRover) vs Traefik (Dokploy).

### Deploy pipeline and jobs

- [ ] Outbox publisher and job dispatcher (`jobs`, `event_outbox`, `event_deliveries`).
- [ ] Retries with backoff, dead-lettering, idempotency keys.
- [ ] Site create → deploy for image, Dockerfile and Compose.
- [ ] Deployment history, revisions and rollback.
- [ ] Logs and stats streaming; crash snapshots/incidents.
- [ ] `dpctl` implementation and minimal UI shell.

---

## P2 — After v0.1

- [ ] Node management: enrollment tokens, drain/rotate, per-node status.
- [ ] Full RBAC matrix and audit trail (Site routes currently use owner/admin/developer/viewer/billing).
- [ ] TOTP/2FA verification end to end.
- [ ] Secret encryption service and encrypted secret storage (writes are rejected until then).
- [ ] Backups with restore verification.
- [ ] Observability: metrics, alerts, incident feed.
- [ ] Database service and per-site databases.
- [ ] Module host: first real module, module migrations, module routes/jobs.
- [ ] Decide SQLite driver: keep CGO `mattn/go-sqlite3` or move to `modernc.org/sqlite`.
- [ ] SQLite tuning: throttle `sessions.last_seen_at`, set pool/lifetime limits, consider read/write pools.

---

## P3 — Consistency and cleanup

- [ ] Pin one Go version everywhere: `go.mod` says 1.26, Dockerfiles say 1.24, README says 1.24.
- [x] `docs/ROADMAP.md` reflects IAM, Site service and health status.
- [x] `docs/API_CONVENTIONS.md` and `api/openapi.yaml` state what is implemented.
- [x] `docs/API_CONVENTIONS.md` matches the 429/401 behavior.
- [x] `docs/THREAT_MODEL.md` statuses match bcrypt, limiter, sessions, tokens and Site RBAC.
- [x] `docs/CONFIG.md` documents session, login, bootstrap and trusted-proxy settings.
- [ ] `docs/TEMPLATE_SPEC.md` example still uses `healthcheck.port` and top-level `env`/`secrets` that `ParseSpec` rejects.
- [ ] Normalize existing error codes to `domain.action.reason`; add a contract test.
- [ ] Reconcile argon2id mentions in `docs/ARCHITECTURE.md`/PRD with bcrypt.
- [x] Single exported `iam.HashToken`.
- [x] `site.ParseSpec` rejects trailing data.
- [ ] Align `site.HealthCheck` (string durations, `Command`) with `runtime.Health`.
- [x] `module.Register` rejects nil and unnamed modules.
- [ ] `deploy/systemd/dp-agent.service`: stop passing the enrollment token on the command line.
- [x] Windows-safe `chmod` test; CGO requirement documented for DB tests.
- [ ] `scripts/api_check.py`: validate all enums, not just Site type/state.
- [ ] Unify repo path: `github.com/OWNER/deploypanel` vs `github.com/hacrex/Deploy-Panel`.
- [x] README status reflects the implemented slice.

---

## Done

- [x] Repository, CI, release workflows drafted.
- [x] Config with secure-default validation.
- [x] Migration runner and SQLite store (forward-only, `ErrDatabaseNewer`, transactional).
- [x] IAM: bcrypt, sessions, API tokens, login/logout/me, rate limiting, owner bootstrap.
- [x] Site domain types, spec validation, state machine, store, service, CRUD API.
- [x] Module registry with dependency ordering, cycle detection and nil guards.
- [x] Boundary tests (core ↛ mod, mod ↛ mod).
- [x] `/healthz`, OpenAPI draft, proto contract, installer, systemd units, Dockerfiles.
- [x] Marketing website.
