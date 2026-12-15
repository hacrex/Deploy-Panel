-- 0003_git_deploys.sql
-- Git deploy support: records of inbound Git provider webhook delivery
-- attempts, verified against git_sources.webhook_secret.

CREATE TABLE git_webhook_deliveries (
    id           TEXT PRIMARY KEY,
    site_id      TEXT NOT NULL REFERENCES sites(id) ON DELETE CASCADE,
    provider     TEXT NOT NULL CHECK (provider IN ('github','gitlab','bitbucket','gitea','generic')),
    event        TEXT NOT NULL,
    delivery_id  TEXT,
    status_code  INTEGER,
    error        TEXT,
    duration_ms  INTEGER,
    at           TEXT NOT NULL
);
CREATE INDEX git_webhook_deliveries_site_at ON git_webhook_deliveries(site_id, at);
