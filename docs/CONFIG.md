# Configuration

`dpd` reads its settings from environment variables with the prefix `DP_`. Defaults live in `internal/config/config.go`, which is the source of truth if this page and the code ever disagree. A config file format is planned; until then the environment is the only source, which also fits systemd `EnvironmentFile` and containers.

`dpd` refuses to start on an invalid value and prints every problem it finds.

## Control plane (`dpd`)

| Variable | Default | Meaning |
|---|---|---|
| `DP_LISTEN` | `127.0.0.1:8080` | Admin UI and API. Must be a loopback address unless `DP_ALLOW_PUBLIC_LISTEN=true` |
| `DP_ALLOW_PUBLIC_LISTEN` | `false` | Opt in to binding `DP_LISTEN` on a non-loopback address. Needed inside containers |
| `DP_PUBLIC_URL` | empty | External URL of the panel, used for links and certificates |
| `DP_AGENT_LISTEN` | `127.0.0.1:8443` | Where node agents connect (mTLS). Set to a reachable address for multi-node installs |
| `DP_DB_DRIVER` | `sqlite` | `sqlite` only for now. `postgres` is planned and is rejected with a clear error |
| `DP_DB_PATH` | `/var/lib/deploypanel/dpd.db` | SQLite file path. The parent directory is created if missing |
| `DP_SECRET_KEY_FILE` | empty | Master key file for encrypting secrets. Mode `0600` or stricter, at least 32 bytes. Not set means secrets cannot be stored yet and `dpd` logs a warning |
| `DP_MODULES` | empty | Comma-separated optional modules to enable. Validated against the modules compiled into the binary; no modules ship yet, so a non-empty value fails at startup instead of being ignored |
| `DP_LOG_LEVEL` | `info` | `debug`, `info`, `warn` or `error` |
| `DP_LOG_TTL` | `7d` | How long site logs are kept. Accepts Go durations plus a `d` suffix (`36h`, `14d`). Parsed now; pruning lands with log storage |
| `DP_METRIC_TTL` | `30d` | How long container metrics are kept. Parsed now; pruning lands with metrics |
| `DP_SESSION_COOKIE_NAME` | `dp_session` | Name of the session cookie |
| `DP_SESSION_LIFETIME` | `24h` | Absolute session lifetime |
| `DP_SESSION_INSECURE` | `false` | Allow a non-`Secure` cookie. Development on plain HTTP only |
| `DP_LOGIN_MAX_ATTEMPTS` | `5` | Failed logins per (email, IP) before lockout |
| `DP_LOGIN_LOCKOUT_FOR` | `15m` | Lockout window duration |
| `DP_TRUSTED_PROXIES` | empty | Comma-separated IPs or CIDRs whose `X-Forwarded-For` is trusted. Empty means the direct peer address is used |
| `DP_BOOTSTRAP_EMAIL` | empty | First owner email. Only used while the users table is empty |
| `DP_BOOTSTRAP_PASSWORD` | empty | First owner password (minimum 8 characters). Set together with the email |
| `DP_BOOTSTRAP_TEAM` | `Default` | Name of the team created for the first owner |

### First owner

A fresh database has no users, so nothing can log in until an owner exists. Create one with:

```
dpd admin create --email you@example.com --team Default
```

It prompts for the password (or reads `DP_ADMIN_PASSWORD`, then `--password`). The command
runs migrations, creates the user, the team and the `owner` membership in one transaction,
and refuses to run if users already exist.

For unattended installs, set `DP_BOOTSTRAP_EMAIL` and `DP_BOOTSTRAP_PASSWORD`; `dpd` creates
the owner on first start and skips the step on later starts.

### Secure defaults

- The admin listener stays on loopback. Put the panel behind the proxy on its own domain with TLS. Binding publicly needs an explicit opt-in, and `dpd` logs a warning when it happens.
- The agent listener is also loopback by default, so a single-node install exposes nothing. Opening it for multi-node use is a deliberate change.

### Creating the secret key

```
umask 077
head -c 48 /dev/urandom | base64 -w0 > /etc/deploypanel/secret.key
chown deploypanel:deploypanel /etc/deploypanel/secret.key
```

That gives 64 characters, which is above the 32-byte minimum. Back this file up separately from the database: without it, encrypted values (environment secrets, deploy keys, database passwords) cannot be read. Losing it is unrecoverable.

### SQLite connection settings

Applied by `internal/store/driver.go` on every connection, not by the migrations:

| Setting | Value | Why |
|---|---|---|
| foreign keys | on | SQLite ignores foreign keys unless enabled per connection |
| journal mode | WAL | Readers do not block the writer |
| busy timeout | 5000 ms | Wait for a lock instead of failing |
| synchronous | NORMAL | Safe with WAL, faster than FULL |
| transaction lock | immediate | Take the write lock at the start of a write transaction |

The driver is `mattn/go-sqlite3`, which needs CGO, so `dpd` is not a fully static binary yet (see `docs/adr/0001-single-binary-go.md`). `dp-agent` and `dpctl` build with `CGO_ENABLED=0`.

## Node agent (`dp-agent`)

The agent is a stub today and takes flags:

| Flag | Meaning |
|---|---|
| `--server` | Control plane agent address, for example `panel.example.com:8443` |
| `--enroll-token` | One-time enrollment token created in the panel. Under systemd the token is supplied through `DP_ENROLL_TOKEN` in `/etc/deploypanel/agent.env` (EnvironmentFile), not on the command line, so it is not visible in `ps`. |

The systemd unit reads these from `DP_SERVER` and `DP_ENROLL_TOKEN` in `/etc/deploypanel/agent.env`. After enrollment the agent stores its client certificate and no longer needs the token.

## Files and locations (systemd install)

| Path | Contents | Owner and mode |
|---|---|---|
| `/usr/local/bin/dpd`, `dp-agent`, `dpctl` | Binaries | root, 0755 |
| `/etc/deploypanel/dpd.env` | Control plane settings | root:deploypanel, 0640 |
| `/etc/deploypanel/agent.env` | Agent settings | root:dp-agent, 0640 |
| `/etc/deploypanel/secret.key` | Master key | deploypanel, 0600 |
| `/var/lib/deploypanel/` | SQLite database and state | deploypanel, 0750 |

## Parsed but not wired yet

These are validated so a typo fails fast, but no code reads them at runtime yet:

- `DP_PUBLIC_URL` — links and ACME challenges. Set it now; it will be used once the proxy and email paths land.
- `DP_AGENT_LISTEN` — the agent gRPC listener is still a stub; the address is reserved.
- `DP_LOG_TTL`, `DP_METRIC_TTL` — pruning needs log and metric storage.

## Planned

- A config file (YAML or TOML) layered under the environment.
- PostgreSQL support, which needs placeholder rebinding in the migration runner.
- Key rotation using the `secret_keys` table and the `v1:<key_id>:...` ciphertext prefix.
