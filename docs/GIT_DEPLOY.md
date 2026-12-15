# Git deploys (F-D2 / F-D3) — design note

**Status:** F-D2 (webhook-driven Git deploys) is implemented: `POST /v1/sites/{siteId}/webhooks` verifies HMAC against `git_sources.webhook_secret`, enqueues a `git` deployment (`source_ref = <repo>@<sha>`), and records each attempt in `git_webhook_deliveries`. F-D3 (`git push` with buildpacks) remains on the roadmap.

## Scope
- **F-D2** (M, v0.2): Deploy from Git (GitHub, GitLab, Bitbucket, Gitea) with webhooks.
- **F-D3** (S, v0.2): `git push` remote with buildpacks.

## Existing pieces (already in the tree)
- `api/openapi.yaml`: deployment contract `POST /v1/sites/{siteId}/deployments`;
  `source_kind` enum includes `git`, `buildpack`, `push`.
- `migrations/0001_core.sql`: `deployments` table (`source_kind`, `source_ref`,
  `triggered_by` default `'manual'` — comment lists `webhook`), `git_sources`
  table (provider, repo_url, branch, deploy_key, webhook_secret, auto_deploy).
- `migrations/0002_platform.sql`: `webhooks` / `webhook_deliveries` (inbound +
  outbound webhooks with delivery history).
- `internal/deploy/deploy.go`: `Service.Create` — revision bump, insert
  deployment (status `queued`), dispatch `site.apply` job via the outbox
  dispatcher with a 10-minute idempotency key.
- `internal/outbox/outbox.go`: job `Dispatcher`, default allowlist includes
  `site.apply`.
- `internal/core/site/service.go`: `CreateDeployment` → `deploy.Service.Create`.

## Intended git deploy flow

### 1. Register a git source
A Site gets a `git_sources` row: provider, repo_url, branch, encrypted
deploy_key, webhook_secret, auto_deploy flag. There is **no Site API field
for this yet** — it must be added (spec/git_source fields on create/update).

### 2. GitHub / GitLab webhook deploy (F-D2)
1. Provider pushes to the configured branch and POSTs its push event to
   `POST /v1/sites/{siteId}/webhooks` (webhook URL configured in the
   provider; the endpoint is intentionally not bearer-authenticated).
2. Panel looks up `git_sources` for the site, verifies the HMAC signature
   against `webhook_secret`, records a `webhook_delivery`.
3. Panel extracts the new commit SHA → `source_ref = <repo>@<sha>`,
   `source_kind = git`.
4. `site.CreateDeployment` → `deploy.Service.Create` bumps the revision,
   inserts `deployments` (status `queued`, `triggered_by='webhook'`),
   and dispatches a `site.apply` job (payload: source_kind, source_ref)
   through the outbox with an idempotency key `site.apply:<site>:<rev>`.
5. Agent picks up the job, shallow-clones the repo at the SHA (deploy key),
   runs buildpack detection (or Dockerfile/compose logic), builds and tags
   `site/<id>:<rev>`, starts the container, and reports status back; panel
   moves the deployment `queued → building → starting → live`.
6. On failure: status `failed`, incident + crash snapshot captured.

### 3. `git push` deploy with buildpacks (F-D3)
1. User pushes to a panel-managed receive endpoint (bare remote / dplt-style
   hook). Panel records the push, extracts SHA/branch.
2. Buildpack detection (`DetectBuildpack`) inspects the file list:
   - `composer.json` → `heroku/php`
   - `package.json` → `heroku/nodejs`
   - `requirements.txt` / `setup.py` / `pyproject.toml` → `heroku/python`
   - `go.mod` → `heroku/go`
   - `Gemfile` → `heroku/ruby`
   - `pom.xml` / `build.gradle` → `heroku/java`
   - `index.html` / `default.html` → `heroku/static`
   First rule in priority order wins; no match → deploy fails fast.
3. Detected buildpack → deployment `source_kind=buildpack`; agent builds with
   the matching builder. A `Dockerfile` in the repo takes precedence
   (dockerfile build) — ordering to be confirmed.

### 4. Rollback
`POST /v1/sites/{siteId}/deployments/{revision}/rollback` promotes an earlier
revision's image without rebuilding (stub: 501 today).

## What was stubbed in this session
- `api/openapi.yaml`: `webhooks` tag, `POST /v1/sites/{siteId}/webhooks`
  (`receiveWebhook`), `WebhookEvent` schema; no provider-specific bodies yet.
- `internal/api/server.go`: `POST /v1/sites/{siteId}/webhooks` registered without bearer/session auth (HMAC-based); `GET`/`POST /v1/sites/{siteId}/git/sources` registered with bearer auth.
- `internal/api/webhooks.go`: `handleReceiveWebhook` implemented — HMAC verification against `git_sources.webhook_secret`, `repo@sha` extraction from the payload, `CreateDeploymentByWebhook`, and `RecordWebhookDelivery` recording.
- `internal/deploy/deploy.go`: `SourceBuildpack`, `SourcePush` constants
  added (openapi enum and DB `CHECK` already included them).
- `internal/deploy/buildpack.go`: `DetectBuildpack(files []string)` heuristic.
- `docs/GIT_DEPLOY.md`: this document.

## Not yet implemented
- `git push` receive endpoint / SSH access for pushes.
- Agent-side clone, buildpack build, image tagging (`site/<id>:<rev>`).
- Deployment status callbacks (`building → live/failed`) and log streaming of
  the build.
- dpctl commands for webhook registration and `git push`.
- Tests for any of the above.

## Verification note
`go build ./...` was already failing before this session: `go.mod` declares
module `github.com/hacrex/Deploy-Panel` while the sources import
`github.com/OWNER/deploypanel/...`. Pre-existing, untouched. New files pass
`gofmt` formatting checks.
