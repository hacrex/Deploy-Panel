# TODO

Working list derived from the architecture review. P0 is done; P1 Site service/API landed.
MVP (v0.1) = agent enrollment + mTLS → Docker runtime → job dispatcher → Caddy proxy → domain/routes → encrypted secrets → deployment pipeline → logs/stats → dpctl.

Legend: `[ ]` open · `[/]` in-progress · `[x]` done · `P0` blocks usable product · `P1` v0.1 · `P2` later · `P3` cleanup

---
## MVP — v0.1 (ordered, single source of truth; do one at a time)

### 1. Agent enrollment & mTLS stream (cmd/dp-agent)
- [x] Implement `cmd/dp-agent` enrollment: one-time token → client cert via `Enroll` RPC
- [x] Maintain bidirectional `Connect` stream with reconnect/backoff
- [x] Agent receives jobs, acks, executes (stub), reports results
- [x] Control-plane agent registry: track enrolled nodes, certs, last_seen
- [x] Signed job issuance + job signer keys on control plane
- [ ] CGO-guarded SQLite test for agent registry (real DB)

### 2. Docker runtime driver (internal/runtime)
- [x] `runtime.DockerDriver`: Apply (pull/create/start/health), Remove
- [x] Logs streaming, Stats sampling, Exec, Events
- [x] Docker socket confined to agent only (driver uses docker CLI)
- [x] Unit tests with fake/mock Docker client where possible

### 3. Job/outbox dispatcher
- [x] Outbox publisher + job dispatcher (`jobs`, `event_outbox`, `event_deliveries`)
- [x] Retries with backoff, dead-lettering, idempotency keys
- [x] Job allowlists and idempotency enforcement on the agent

### 4. Caddy proxy driver (internal/proxy)
- [x] `proxy.CaddyDriver` against Caddy admin API (atomic load, last-known-good rollback)
- [x] Bind Caddy admin API to loopback / Unix socket (configurable adminURL)
- [x] Route model: host, path prefix, TLS mode, redirect, static root, headers, upstream
- [ ] Persist Caddy data (certs); HTTP-01 vs DNS-01
- [x] Validate config before applying; keep previous config on failure

### 5. Domain management API
- [x] `/v1/sites/{siteId}/domains` add/remove/set-primary routes
- [x] Domain validation + uniqueness (hostname, path_prefix)

### 6. Encrypted secrets
- [x] Secret encryption service (encrypt/decrypt at rest)
- [x] Encrypted secret storage; writes rejected until service exists
- [x] Secrets never returned by GET endpoints

### 7. Deployment pipeline
- [x] Site create → deploy for image, Dockerfile and Compose
- [x] Deployment history, revisions and rollback routes
- [x] `/v1/sites/{siteId}/deployments` and rollback routes
- [x] Job dispatch via outbox to agents

### 8. Logs and stats
- [/] Log ingestion + streaming (`/v1/sites/{siteId}/logs`)
- [/] Stats storage/retrieval (`/v1/sites/{siteId}/stats`)
- [/] Crash snapshots / incidents (`/v1/sites/{siteId}/incidents`)

### 9. dpctl
- [x] `dpctl login`, `sites list|create|delete`, `deploy <site>`, `logs <site>`
- [/] `dpctl backup`, `import` (stubs OK for MVP)

### 10. End-to-end smoke test
- [ ] Fresh VPS → deployed app in under 10 minutes (documented steps)
- [ ] Idle RSS under 150 MB
- [ ] Zero public admin ports (installer self-test)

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

- [x] Pin one Go version everywhere: `go.mod`, Dockerfiles and README now all say 1.24.
- [x] `docs/ROADMAP.md` reflects IAM, Site service and health status.
- [x] `docs/API_CONVENTIONS.md` and `api/openapi.yaml` state what is implemented.
- [x] `docs/API_CONVENTIONS.md` matches the 429/401 behavior.
- [x] `docs/THREAT_MODEL.md` statuses match bcrypt, limiter, sessions, tokens and Site RBAC.
- [x] `docs/CONFIG.md` documents session, login, bootstrap and trusted-proxy settings.
- [x] `docs/TEMPLATE_SPEC.md` example uses fields `ParseSpec` accepts (nested `healthcheck`, no top-level `env`/`secrets`).
- [ ] Normalize existing error codes to `domain.action.reason`; add a contract test.
- [ ] Reconcile argon2id mentions in `docs/ARCHITECTURE.md`/PRD with bcrypt. Follow-up: code uses bcrypt only; no code change made.
- [x] Single exported `iam.HashToken`.
- [x] `site.ParseSpec` rejects trailing data.
- [ ] Align `site.HealthCheck` (string durations, `Command`) with `runtime.Health`.
- [x] `module.Register` rejects nil and unnamed modules.
- [x] `deploy/systemd/dp-agent.service`: stop passing the enrollment token on the command line. `--enroll-token` removed from ExecStart; the token is read from `DP_ENROLL_TOKEN` in `/etc/deploypanel/agent.env` via `EnvironmentFile`, so it is no longer visible in `ps`.
- [x] Windows-safe `chmod` test; CGO requirement documented for DB tests.
- [ ] `scripts/api_check.py`: validate all enums, not just Site type/state.
- [x] Unify repo path: module path, proto `go_package`, README and systemd references now use `github.com/hacrex/Deploy-Panel`.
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
