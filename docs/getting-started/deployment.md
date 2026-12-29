# Deployment Guide

## Environment Variables

| Variable | Default | Description |
|----------|---------|-------------|
| `PORT` | `2187` | HTTP listen port |
| `BASE_URL` | `/` | Base URL path for reverse proxy subdirectory deployments |
| `DB_PATH` | `/config/capacitarr.db` | SQLite database file path |
| `JWT_SECRET` | (auto-generated) | Secret for signing JWT tokens. Set for persistent sessions across restarts |
| `SECURE_COOKIES` | `false` | Set to `true` when serving over HTTPS |
| `CORS_ORIGINS` | (none) | Comma-separated CORS origins (e.g. `http://localhost:3000`) |
| `DEBUG` | `false` | Enable debug logging |
| `PUID` | `1000` | User ID for the container process (Docker only) |
| `PGID` | `1000` | Group ID for the container process (Docker only) |

---

## Reverse Proxy Configuration

### Subdomain Deployment

The simplest approach — no `BASE_URL` configuration required.

#### Traefik (Docker labels)

```yaml
services:
  capacitarr:
    image: ghcr.io/ghent/capacitarr:stable
    environment:
      - JWT_SECRET=your-secret-here
      - SECURE_COOKIES=true
    labels:
      - "traefik.enable=true"
      - "traefik.http.routers.capacitarr.rule=Host(`capacitarr.example.com`)"
      - "traefik.http.routers.capacitarr.tls=true"
      - "traefik.http.services.capacitarr.loadbalancer.server.port=2187"
```

#### Caddy

```
capacitarr.example.com {
    reverse_proxy capacitarr:2187
}
```

#### nginx

```nginx
server {
    server_name capacitarr.example.com;

    location / {
        proxy_pass http://127.0.0.1:2187;
        proxy_set_header Host $host;
        proxy_set_header X-Real-IP $remote_addr;
        proxy_set_header X-Forwarded-For $proxy_add_x_forwarded_for;
        proxy_set_header X-Forwarded-Proto $scheme;
    }
}
```

### Subdirectory Deployment

When serving Capacitarr at a subdirectory (e.g. `https://example.com/capacitarr/`), set `BASE_URL`:

```yaml
services:
  capacitarr:
    image: ghcr.io/ghent/capacitarr:stable
    environment:
      - BASE_URL=/capacitarr/
      - JWT_SECRET=your-secret-here
      - SECURE_COOKIES=true
```

Only `BASE_URL` is needed. The frontend HTML is rewritten at startup to use the correct asset paths, API base URL, Vue Router base path, and icon href. Authentication cookies and the `capacitarr-locale` cookie are scoped to `BASE_URL`. The container healthcheck talks to the container itself and must use the prefixed health path, for example `http://localhost:2187/capacitarr/api/v1/health`. The image healthcheck script reads `BASE_URL` at runtime.

Reverse proxies must forward the full prefixed path. Do not strip the prefix.

#### Traefik (Docker labels)

```yaml
labels:
  - "traefik.http.routers.capacitarr.rule=Host(`example.com`) && PathPrefix(`/capacitarr`)"
```

> **Note:** Do **not** use a `stripprefix` middleware with Capacitarr. When `BASE_URL` is set, the application expects to receive the full prefixed path and handles routing internally. Stripping the prefix causes asset and API route mismatches.

#### Caddy

```
example.com {
    @capacitarr path /capacitarr /capacitarr/*
    handle @capacitarr {
        reverse_proxy capacitarr:2187
    }
}
```

> **Note:** Match both `/capacitarr` and `/capacitarr/`. `handle /capacitarr/*` does not match `/capacitarr` without a trailing slash. Use `handle` (not `handle_path`). The `handle_path` directive strips the prefix before forwarding, but Capacitarr expects to receive the full prefixed path when `BASE_URL` is set.

#### nginx

```nginx
# /capacitarr without a trailing slash is redirected to /capacitarr/
location /capacitarr/ {
    proxy_pass http://127.0.0.1:2187/capacitarr/;
    proxy_set_header Host $host;
    proxy_set_header X-Real-IP $remote_addr;
    proxy_set_header X-Forwarded-For $proxy_add_x_forwarded_for;
    proxy_set_header X-Forwarded-Proto $scheme;
}

# SSE endpoint — disable buffering for real-time event streaming
location /capacitarr/api/v1/events {
    proxy_pass http://127.0.0.1:2187/capacitarr/api/v1/events;
    proxy_set_header Host $host;
    proxy_set_header X-Real-IP $remote_addr;
    proxy_set_header X-Forwarded-For $proxy_add_x_forwarded_for;
    proxy_set_header X-Forwarded-Proto $scheme;
    proxy_set_header Connection '';
    proxy_http_version 1.1;
    chunked_transfer_encoding off;
    proxy_buffering off;
    proxy_cache off;
    proxy_read_timeout 86400s;
}
```

---

## SSE (Server-Sent Events) Proxy Configuration

Capacitarr uses Server-Sent Events (SSE) for real-time updates via `GET /api/v1/events`. SSE requires that reverse proxies do **not** buffer responses — otherwise events will queue up and arrive in batches instead of streaming in real-time.

### nginx

Add `proxy_buffering off` and increase timeouts for the SSE endpoint:

```nginx
location /api/v1/events {
    proxy_pass http://127.0.0.1:2187;
    proxy_set_header Host $host;
    proxy_set_header X-Real-IP $remote_addr;
    proxy_set_header X-Forwarded-For $proxy_add_x_forwarded_for;
    proxy_set_header X-Forwarded-Proto $scheme;
    proxy_set_header Connection '';
    proxy_http_version 1.1;
    chunked_transfer_encoding off;
    proxy_buffering off;
    proxy_cache off;
    proxy_read_timeout 86400s;
}
```

### Caddy

Caddy handles SSE correctly by default — no special configuration is needed. Caddy does not buffer proxied responses, so events stream through immediately.

### Traefik

Traefik handles SSE correctly by default. If you have custom middleware that buffers responses, ensure it does not apply to the `/api/v1/events` path.

### Cloudflare

If you use Cloudflare in front of your reverse proxy, note that Cloudflare's free plan buffers HTTP responses. SSE connections will work but events may arrive with latency. To avoid this:

- Use a Cloudflare **orange cloud off** (DNS only) rule for the SSE path
- Or upgrade to a plan that supports streaming responses

---

## Authentication Proxies (Authelia / Authentik / Organizr)

You can put an authentication proxy in front of Capacitarr. You then sign in twice: once to the proxy, and once to Capacitarr with its own username and password. To use your provider's login for Capacitarr as well, set up [OIDC](configuration.md#oidc-experimental).

If other apps use Capacitarr's API through the proxy, they cannot complete the proxy's login. Let `/api/v1/` through without it. Capacitarr still requires a session or an API key there.

The login rate limit counts attempts per connecting address, so everyone behind the same proxy shares one limit of 10 attempts per 15 minutes.

### Upgrading from `AUTH_HEADER`

Version 4.0.0 removed `AUTH_HEADER`, which signed you in from a header sent by the proxy. Capacitarr ignores the variable and logs a warning if it is still set.

Capacitarr has one account. Earlier versions also created one for each name that the proxy sent. The upgrade keeps your own account and removes those, along with any API keys generated while the proxy had signed you in. Generate a new key under **Settings** → **Security** if an app stops connecting.

If you never chose a username and password, the account that the proxy created stays, but it has no password. [Set one](../guides/troubleshooting.md#forgotten-password) after the upgrade.

---

## Database Backups

Capacitarr stores all configuration, rules, audit history, and statistics in a single SQLite database file at `/config/capacitarr.db`. This is the only file you need to back up.

### Automatic Backups

Capacitarr saves copies of its database in `/config/backups/`:

- `capacitarr-YYYYMMDD.db`: saved at startup and once a day, using the UTC date. A later backup on the same day replaces the earlier one. **Settings** controls how many are kept.
- `pre-upgrade-schema-N.db`: saved before an upgrade changes the database. `N` is the database version from before the upgrade. The three newest are kept.

If the copy cannot be saved, Capacitarr does not start the upgrade and leaves the database as it was. The log says why, usually a full disk or a folder it cannot write to.

#### Going Back to the Previous Version

Changes made after the upgrade are lost.

1. Stop the container.
2. In `/config`, move `capacitarr.db` somewhere else, along with `capacitarr.db-wal` and `capacitarr.db-shm` if they exist. Leaving those two behind can damage the restored database.
3. Copy the newest `backups/pre-upgrade-schema-N.db` to `/config/capacitarr.db`.
4. Set the image tag to the version you used before, and start the container.

### Backup Methods

#### Copy an Automatic Backup

The files in `/config/backups/` are complete copies, so you can copy them while Capacitarr is running.

#### Copy the Database

Stop Capacitarr first. While it runs, recent changes can be in a separate `capacitarr.db-wal` file, so a copy of `capacitarr.db` alone may be out of date or damaged.

```bash
docker compose stop capacitarr
cp /path/to/config/capacitarr.db /path/to/backup/capacitarr-$(date +%Y%m%d).db
docker compose start capacitarr
```

### What's Included

The database contains:

- **Authentication:** User credentials and API keys
- **Integrations:** Connection URLs and API keys for \*arr apps, Plex, Tautulli, etc.
- **Preferences:** Scoring weights, execution mode, poll interval, thresholds
- **Custom Rules:** All user-defined keep/remove rules
- **Notification Channels:** Discord/Apprise webhook configurations
- **Audit Log:** History of all deletions and dry-runs
- **Approval Queue:** Pending, approved, and snoozed items
- **Engine Statistics:** Run history and lifetime counters
- **Disk Groups:** Detected mount points and threshold settings

### Backup Recommendations

- Back up before upgrading Capacitarr to a new version
- Schedule regular backups (daily or weekly) for production use
- Store backups in a separate location from the `/config` volume
- The database file is typically small (under 50 MB) even with extensive history
