# DeployPanel v0.1 — E2E Smoke Test Procedure

## Goal
Fresh VPS → deployed app in under 10 minutes; idle RSS under 150 MB; no public admin ports exposed.

## Prerequisites
- Fresh Ubuntu 22.04+ VPS with Docker installed and running
- `dpd` binary (built from `origin/main`, `CGO_ENABLED=1 go build -o bin/dpd ./cmd/dpd`)
- `dp-agent` binary (built from `origin/main`, `CGO_ENABLED=0 go build -o bin/dp-agent ./cmd/dp-agent`)
- `dpctl` binary (built from `origin/main`, `CGO_ENABLED=0 go build -o bin/dpctl ./cmd/dpctl`)
- A DNS name resolving to the VPS (e.g., `panel.example.com`)
- Port 80/443 open for Caddy proxy; SSH (22) open for admin only

## Step 1: Generate master key
```bash
umask 077
head -c 48 /dev/urandom | base64 -w0 > /etc/deploypanel/secret.key
chmod 600 /etc/deploypanel/secret.key
chown root:deploypanel /etc/deploypanel/secret.key
```

## Step 2: Create deploypanel user
```bash
useradd -r -s /bin/bash -d /var/lib/deploypanel deploypanel
mkdir -p /var/lib/deploypanel /etc/deploypanel
chown deploypanel:deploypanel /var/lib/deploypanel
```

## Step 3: Configure dpd
Create `/etc/deploypanel/dpd.env`:
```bash
DP_DB_PATH=/var/lib/deploypanel/dpd.db
DP_SECRET_KEY_FILE=/etc/deploypanel/secret.key
DP_LISTEN=127.0.0.1:8080
DP_AGENT_LISTEN=127.0.0.1:8443
DP_PUBLIC_URL=https://panel.example.com
DP_LOG_LEVEL=info
DP_SESSION_COOKIE_NAME=dp_session
```

## Step 4: Start dpd
```bash
DP_DB_PATH=/var/lib/deploypanel/dpd.bin/dpd \
  --env-file /etc/deploypanel/dpd.env \
  /usr/local/bin/dpd
```
Verify: `curl http://127.0.0.1:8080/healthz` → `{"status":"ok","version":"0.0.0-dev"}`

## Step 5: Bootstrap first owner
```bash
./bin/dpd admin create --email admin@example.com --team Default --password changeme
```

## Step 6: Generate enrollment token
```bash
# Via dpctl (login first)
./bin/dpctl login --email admin@example.com --password changeme
./bin/dpctl enroll-token create --name node-1
```

## Step 7: Configure and start dp-agent
Create `/etc/deploypanel/agent.env`:
```bash
DP_SERVER=127.0.0.1:8443
DP_ENROLL_TOKEN=<token-from-step-6>
```

```bash
/usr/local/bin/dp-agent --server 127.0.0.1:8443 --enroll-token <token>
```
Verify: agent appears online in dpd (check via API or UI).

## Step 8: Deploy a site via API
```bash
curl -X POST http://127.0.0.1:8080/v1/sites \
  -H "Cookie: dp_session=<cookie-from-login>" \
  -H "Content-Type: application/json" \
  -d '{
    "team_id": "<team-id>",
    "slug": "test-app",
    "name": "Test App",
    "type": "container",
    "spec": "{\"image\":\"nginx:alpine\",\"port\":80}",
    "domains": ["test-app.example.com"]
  }'
```

## Step 9: Verify deployment
```bash
# Check site status
curl http://127.0.0.1:8080/v1/sites/<site-id>

# Check deployment
curl http://127.0.0.1:8080/v1/sites/<site-id>/deployments

# Check logs (SSE)
curl -N http://127.0.0.1:8080/v1/sites/<site-id>/logs?follow=false

# Check stats
curl http://127.0.0.1:8080/v1/sites/<site-id>/stats
```

## Step 10: Verify security
- `dpd` listener is on 127.0.0.1:8080 only (no public admin port)
- `dp-agent` exposes no inbound ports (outbound mTLS only)
- Idle RSS of dpd process < 150 MB (`ps -o rss=`)

## Exit Criteria
- [ ] `GET /healthz` returns `{"status":"ok"}`
- [ ] Owner bootstrap succeeds
- [ ] Agent enrolls and shows status "online"
- [ ] Site create returns 201 with site ID
- [ ] Deployment completes (container running)
- [ ] `/logs` returns container log lines
- [ ] `/stats` returns CPU/memory samples
- [ ] `dpd` idle RSS < 150 MB
- [ ] No port other than 80/443/22 is publicly exposed
