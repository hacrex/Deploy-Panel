# DeployPanel

> **Deploy anything. See everything. Trust the defaults.**

A lightweight, self-hosted web panel that runs everything as a **Site**: container apps, Compose stacks, PHP and WordPress sites, Node and Python apps, static sites and reverse proxies. It combines the deploy experience of CapRover, Coolify, Dokploy and Dokku with the hosting features of CloudPanel and CyberPanel, and adds built-in observability, secure-by-default access and restore-tested backups.

## Status: v0.1 — Best single-server PaaS

DeployPanel v0.1 is installable and testable on a fresh VPS. Core engine is complete: config, SQLite migrations, IAM (login, sessions, rate limiting, owner bootstrap), Site domain model, `/v1/sites` CRUD, agent + Docker + Caddy drivers, deployments, encrypted secrets, logs/stats streaming, crash snapshots, CLI, and a React/SvelteKit web UI. The agent, Docker driver, Caddy proxy, deployments, logs API, and encrypted secrets are all implemented and tested.

## Competitive comparison

| Capability | CapRover | Coolify | Dokploy | Dokku | CloudPanel | CyberPanel | DeployPanel v0.1 |
|---|---|---|---|---|---|---|---|
| Docker apps | ✅ | ✅ | ✅ | ✅ | ❌ | Limited | ✅ |
| Compose | Limited | ✅ | ✅ | ❌ | ❌ | ❌ | ✅ |
| Git webhook deploys | ✅ | ✅ | ✅ | ❌ | ❌ | ❌ | Stubbed* |
| `git push` deploy | ❌ | ❌ | ❌ | ✅ | ❌ | ❌ | Planned (v0.2) |
| One-click app marketplace | ✅ | ✅ | ✅ | Plugins | ✅ | ✅ | Planned (v0.2–v1.0) |
| Multi-server / agents | Swarm | SSH | Swarm/SSH | ❌ | ❌ | ❌ | ✅ (v0.3) |
| Teams / RBAC | ❌ | ✅ | ✅ | ❌ | ✅ | ✅ | ✅ |
| PHP / WordPress hosting | ❌ | ❌ | ❌ | ❌ | ✅ | ✅ | ❌ (v0.2) |
| Per-site users / SFTP | ❌ | ❌ | ❌ | ❌ | No | ✅ | ❌ (v0.2) |
| Managed databases | ❌ | ❌ | ❌ | ❌ | No | ✅ | ❌ (v0.2) |
| Email hosting | ❌ | ❌ | ❌ | ❌ | ❌ | ✅ | ❌ (v1.0, integrated) |
| DNS management | ❌ | ❌ | ❌ | ❌ | ❌ | ✅ | ❌ (v0.4, module) |
| File manager | ❌ | ❌ | ❌ | ❌ | No | ✅ | ❌ (v0.3) |
| Reseller / packages | ❌ | ❌ | ❌ | ❌ | ❌ | ✅ | ❌ (v0.4) |
| Built-in monitoring | Basic | Basic | Basic | ❌ | Basic | Basic | ✅ Core feature |
| S3 backups | ❌ | ✅ | ✅ | Plugin | ✅ | ✅ | ✅ (v0.2) |
| Restore-tested backups | ❌ | No | No | ❌ | No | No | ✅ Planned |
| Signed releases + SBOM | ❌ | ❌ | ❌ | ❌ | ❌ | ❌ | ✅ |
| No public admin port | ✅ | ✅ | ✅ | ✅ | ❌ | ❌ | ✅ |
| Agent mTLS, no SSH keys | ❌ | ❌ | ❌ | ❌ | ❌ | ❌ | ✅ |

*Git webhook infrastructure (webhook endpoints, HMAC verification, git_sources table) is stubbed in v0.1; full Git webhook deploys land in v0.2.*

## Read in this order

0. [docs/BRAND.md](docs/BRAND.md): name, story, voice and vocabulary
1. [docs/PRD.md](docs/PRD.md): problem, goals, personas, requirements, risks, open questions
2. [docs/ARCHITECTURE.md](docs/ARCHITECTURE.md): components, deploy flow, isolation, security, protocol
3. [docs/SITE_DATA_MODEL.md](docs/SITE_DATA_MODEL.md): the Site entity and everything attached to it
4. [docs/MODULES.md](docs/MODULES.md): core vs optional modules, interfaces, events
5. [docs/ROADMAP.md](docs/ROADMAP.md): milestones and the first four weeks
   [docs/CONFIG.md](docs/CONFIG.md): every `DP_*` setting, key handling, file locations
   [docs/THREAT_MODEL.md](docs/THREAT_MODEL.md): assets, trust boundaries and threat catalog
   [docs/TEMPLATE_SPEC.md](docs/TEMPLATE_SPEC.md): site template catalog and unified spec
   [docs/API_CONVENTIONS.md](docs/API_CONVENTIONS.md): REST API conventions (auth, errors, pagination)
   [docs/TESTING.md](docs/TESTING.md): test layers, CI and local smoke test
6. [docs/adr/](docs/adr/): decisions, all currently Proposed
7. [docs/SMOKE_TEST.md](docs/SMOKE_TEST.md): fresh VPS → deployed app E2E procedure

## Layout

```
cmd/dpd             control plane: config, SQLite, migrations, /healthz, agent gRPC server
cmd/dp-agent        node agent: enrollment, mTLS Connect, Docker driver, telemetry streaming
cmd/dpctl           CLI: login, sites, deployments, logs
internal/config     DP_* environment config with secure-default validation (tested)
internal/store      SQLite open and forward-only migration runner (tested)
internal/core/site  Site types, spec validation, state machine, CRUD (tested)
internal/core/iam   Auth, sessions, tokens, rate limiting, bootstrap (tested)
internal/core/obs   Log/metric storage, incident storage, streaming (tested)
internal/deploy     Deployment pipeline: rollback, outbox dispatch (tested)
internal/runtime    DockerDriver: Apply/Remove/Logs/Stats/Exec/Events
internal/proxy      CaddyDriver: atomic route load + last-known-good rollback
internal/secrets    AES-256-GCM encryption at rest, write-only (tested)
internal/agent      Node registry, signer, gRPC Enroll/Connect, job signing (tested)
internal/outbox     Event outbox + job dispatcher with retries (tested)
internal/module     Module interface and dependency ordering (tested)
internal/boundary   Test that enforces core/module import rules
internal/api        REST API: /v1/sites, /v1/auth, /v1/me, /v1/sites/*/logs, /stats, /incidents, /webhooks
internal/obs        Log and metric storage/retrieval
internal/outbox     Event outbox + job dispatcher
migrations/         forward-only SQL (core + platform tables), embedded in dpd
proto/              agent gRPC contract (buf)
api/                OpenAPI draft
deploy/             Dockerfiles, dev compose, systemd units, installer, env example
scripts/            schema and API checks
mod/                optional modules (none yet)
web/                UI placeholder (SPA, served embedded by dpd)
docs/               PRD, architecture, data model, modules, config, roadmap, brand, ADRs
.github/            CI, release and dependabot
```

## Try it

```bash
make ci            # gofmt, vet, tests, schema check, API check
make build         # bin/dpd, bin/dp-agent, bin/dpctl (dpd needs CGO and a C compiler)
DP_DB_PATH=/tmp/dpd.db ./bin/dpd    # GET http://127.0.0.1:8080/healthz
./bin/dpctl login   # then: sites list|create|delete, deploy <site>, logs <site>
```

Settings are `DP_*` environment variables, see [docs/CONFIG.md](docs/CONFIG.md). `dpd` refuses to listen on a non-loopback address unless you opt in.

Requires Go 1.26+, a C compiler (SQLite driver), and Python 3 with PyYAML for the checks.
Module path is `github.com/hacrex/Deploy-Panel` (go.mod and proto `go_package`).

The UI (`web/`) is a SvelteKit SPA served embedded by `dpd`; build it with `make website-build` or let `make build` include it.

## Open decisions

See PRD section 9: license, mail server choice, PHP runtime model, SQLite-only vs optional Postgres. The name is decided: DeployPanel, always written in full.
