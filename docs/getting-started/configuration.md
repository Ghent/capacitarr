# Configuration Reference

Capacitarr is configured entirely through environment variables. All variables are optional — sensible defaults are used when a variable is not set.

## General

| Variable | Default | Required | Description |
|----------|---------|----------|-------------|
| `PORT` | `2187` | No | HTTP listen port for the Capacitarr server. |
| `BASE_URL` | `/` | No | Base URL path for reverse proxy subdirectory deployments. Must start and end with `/`. Example: `/capacitarr/`. The app, healthcheck, cookies, and icon follow this prefix. |
| `DB_PATH` | `/config/capacitarr.db` | No | File path for the SQLite database. The directory must exist and be writable. |
| `DEBUG` | `false` | No | Enable debug logging. Set to `true` for verbose output. In debug mode, CORS defaults to `*` (allow all origins). |

## Authentication

| Variable | Default | Required | Description |
|----------|---------|----------|-------------|
| `JWT_SECRET` | *(auto-generated)* | Recommended | Secret key for signing JWT authentication tokens. If not set, a random secret is generated at startup — sessions will not persist across container restarts. Set this for stable sessions. |
| `SECURE_COOKIES` | `false` | No | Set to `true` when serving Capacitarr over HTTPS. Marks authentication cookies with the `Secure` flag so they are only sent over encrypted connections. |

Capacitarr has one account, which you create at your first login. Signing in starts a session that lasts 1 day, or 7, 30, or 90 days if you change it under **Settings** → **Security**. A change applies from your next sign-in. Without `JWT_SECRET`, a restart always signs you out. Logging out ends the session, and changing your username or password ends all of them. If you forget your password, see [Forgotten Password](../guides/troubleshooting.md#forgotten-password).

### OIDC (experimental)

You can sign in through an OpenID Connect provider such as Authelia, Authentik, Keycloak, or Pocket ID. This is optional and off by default. It adds a button to the login page and signs you in to the same account as your password.

!!! note
    OIDC is experimental. It has only been tested with Dex, so please report problems with other providers on GitHub.

| Variable | Description |
|----------|-------------|
| `OIDC_ISSUER` | Address of the provider, exactly as it appears in its discovery document. Use HTTPS. |
| `OIDC_CLIENT_ID` | Client ID from the provider |
| `OIDC_CLIENT_SECRET` | Client secret from the provider |
| `OIDC_REDIRECT_URL` | The address you open Capacitarr at, followed by `api/v1/auth/oidc/callback`. Include `BASE_URL` if you use it. |
| `OIDC_ALLOWED_USER` | The subject (`sub`) of the one user who may sign in |

To set it up:

1. Create your account in Capacitarr with a username and password, if you have not done so.
2. Register Capacitarr with your provider as a confidential client that authenticates with a secret. Set the redirect URI to the same value as `OIDC_REDIRECT_URL`.
3. Set all variables except `OIDC_ALLOWED_USER` and restart Capacitarr.
4. Select **Sign in with OIDC**. Capacitarr refuses the sign-in and writes your subject to its log.
5. Check that the attempt in the log is yours, set `OIDC_ALLOWED_USER` to that subject, and restart again.

```yaml
environment:
  - OIDC_ISSUER=https://auth.example.com
  - OIDC_CLIENT_ID=capacitarr
  - OIDC_CLIENT_SECRET=your-client-secret
  - OIDC_REDIRECT_URL=https://capacitarr.example.com/api/v1/auth/oidc/callback
  - OIDC_ALLOWED_USER=your-subject
```

Your password keeps working, so a problem with the provider cannot lock you out. Logging out of Capacitarr does not log you out of the provider.

## CORS

| Variable | Default | Required | Description |
|----------|---------|----------|-------------|
| `CORS_ORIGINS` | *(none)* | No | Comma-separated list of allowed CORS origins. Example: `http://localhost:3000,https://app.example.com`. When not set: same-origin only (unless `DEBUG=true`, which allows all origins). |

## Docker

These variables are handled by the container entrypoint script, not the Go backend.

| Variable | Default | Required | Description |
|----------|---------|----------|-------------|
| `PUID` | `1000` | No | User ID for the container process. Used to set file ownership on the `/config` volume. |
| `PGID` | `1000` | No | Group ID for the container process. Used to set file ownership on the `/config` volume. |

## Example: Docker Compose

```yaml
services:
  capacitarr:
    image: ghentstarshadow/capacitarr:stable
    container_name: capacitarr
    ports:
      - "2187:2187"
    environment:
      - PUID=1000
      - PGID=1000
      - JWT_SECRET=change-me-to-a-random-string
      - SECURE_COOKIES=true
      - DEBUG=false
    volumes:
      - capacitarr-config:/config
    security_opt:
      - no-new-privileges:true
    cap_drop:
      - ALL
    cap_add:
      - CHOWN
      - DAC_OVERRIDE
      - SETUID
      - SETGID
    restart: unless-stopped

volumes:
  capacitarr-config:
```

## Example: Subdirectory Deployment

When running behind a reverse proxy at a subdirectory (e.g., `https://example.com/capacitarr/`):

```yaml
environment:
  - BASE_URL=/capacitarr/
  - JWT_SECRET=change-me-to-a-random-string
  - SECURE_COOKIES=true
```

Only `BASE_URL` is needed. The frontend HTML is rewritten at startup to use the correct asset paths, API base URL, Vue Router base path, and icon href. Auth and locale cookies are scoped to `BASE_URL`. The container healthcheck reads `BASE_URL` and probes `http://localhost:2187${BASE_URL}api/v1/health`.

See the [Deployment Guide](deployment.md) for full reverse proxy configuration examples. Healthchecks must use the prefixed path; probing `/api/v1/health` fails when `BASE_URL` is not `/`.

## Data & Backup

All persistent data is stored in a single SQLite database file:

| File | Default Path | Description |
|------|-------------|-------------|
| `capacitarr.db` | `/config/capacitarr.db` | All application data: integrations, rules, preferences, audit logs, engine stats, disk groups, notification channels, and authentication credentials. |

The `/config` directory (mapped via Docker volumes) is the **only directory that needs to be backed up**. No other files or directories contain user data.

### Backup Recommendations

- **Stop the container** before copying the database to ensure consistency: `docker compose stop && cp /path/to/volume/capacitarr.db backup.db && docker compose start`
- Alternatively, use [SQLite's `.backup` command](https://www.sqlite.org/cli.html#special_commands_to_sqlite3_dot_commands_) for online backups.
- The database path can be customized via the `DB_PATH` environment variable.

### Settings Export & Import

Capacitarr provides a built-in settings export/import feature that lets you back up and restore your configuration without dealing with raw database files.

#### Exporting Settings

1. Navigate to **Settings** → **Backup & Restore**
2. Select which sections to include in the export:
   - **Preferences** — Scoring weights, default disk group mode, tiebreaker method
   - **Rules** — All custom protection rules
   - **Integrations** — Integration names, types, URLs, and enabled status
   - **Disk Groups** — Mount paths, threshold/target percentages, custom sizes, and which disk each app uses
   - **Notifications** — Channel names, types, event subscriptions, and Apprise tags
3. Click **Export** to download a JSON file

> **Tip:** A **Backup & Restore** shortcut on the Scoring Engine page navigates to Settings with the Rules section pre-selected, making rules-only backups a single click.

#### Importing Settings

1. Navigate to **Settings** → **Backup & Restore**
2. Upload a previously exported JSON file
3. Review the import preview showing which sections are available
4. Select which sections to import (you can choose a subset)
5. Click **Import** to apply the settings

#### What's Included and Excluded

For security, **sensitive credentials are always stripped** from exports:

| Section | Included | Excluded |
|---------|----------|----------|
| **Preferences** | All scoring weights, default disk group mode, tiebreaker | Internal IDs, timestamps |
| **Rules** | Field, operator, value, effect, enabled, integration reference | Internal IDs |
| **Integrations** | Name, type, URL, enabled status | **API keys** |
| **Disk Groups** | Mount path, threshold %, target %, custom size, chosen disk of each app | Execution mode, transient disk usage data |
| **Notifications** | Name, type, enabled, subscriptions, Apprise tags | **Webhook URLs** |

After importing integrations or notification channels, you will need to re-enter API keys and webhook URLs manually.

#### Several Disks at One Mount Path

If you chose which disk each app uses, the backup contains those choices. An import restores them only if it can match every app by type and name:

- If the import changes which apps share a disk, that disk goes to dry-run and its queue is cleared, as if you had changed the disks yourself.
- If the apps do not match, the disks at that path are skipped and your settings there stay as they are. If you have not chosen the disks here either, automatic cleanup pauses there until you do.
- A backup without disk choices, such as an older one, updates the thresholds of every disk at the path. It never undoes a split.

#### Rules-Only Backup

To back up just your custom rules, select only the **Rules** section during export. This produces a portable JSON file containing all your protection rules that can be imported into another Capacitarr instance. Integration references use human-readable names instead of IDs for cross-instance compatibility.

## Apps With the Same Mount Path

The \*arr apps report a path for each disk, such as `/media`, but not which disk it is. If several apps report the same path, Capacitarr treats them as sharing one disk. That is right for most setups.

The same applies if one path is inside another. For example, Radarr reports `/data/media` and Sonarr reports `/data`, with its shows in `/data/media/tv`. Both apps then belong to the card for `/data/media`.

If the apps are on different disks, choose the disk of each app:

1. Go to the **Rules** page and find the path under **Disk Thresholds**
2. Click **Change disks**
3. Give apps that share a disk the same number, and apps on different disks different numbers
4. Click **Save**, then check the thresholds and mode of each disk

Each disk then has its own card, usage, thresholds, and mode. Media is only deleted from the disk that is full.

Every disk whose apps change goes to **dry-run**, so nothing is deleted until you choose a mode again. Its custom size, sunset countdowns, and queued deletions are cleared. Snoozed items and your own approval requests stay.

### Automatic Cleanup Is Paused

If the apps at one path report total or free space that is more than 1% of the disk's size apart, they may be on different disks. Capacitarr then pauses automatic cleanup of that disk, including sunset countdowns, until you choose the disks. Deletions that you start or approve yourself still work. So do dry runs, but until you choose the disks, they may use the wrong disk size.

The same applies if one app reports a size for its disk and another one does not, because there is nothing to compare. To see what an app reports, open **System** → **Status** in that app and look at **Disk Space**.

Some pooled storage, such as ZFS, reports different numbers for one disk. In that case, give all apps the same number. You are only asked again if a new app reports different numbers or no size.

> **Note:** Different disks with nearly the same size and free space cannot be detected. If your apps use different disks at the same path, choose the disks yourself.

If you add an app to a path that already has several disks, nothing is cleaned up automatically for that app until you choose its disk.

## Recycle Bins

Radarr, Sonarr, Lidarr, and Readarr can move deleted files to a recycle bin folder instead of deleting them. Those files still take up space. The disk would stay full, and every run would delete more media.

Capacitarr therefore pauses automatic cleanup of every disk that an app with a recycle bin uses, also for the other apps on that disk. This applies to auto, approval, and sunset mode, even if the recycle bin is on another disk. Dry runs still work. So do deletions that you start or approve yourself, but they may not free any space.

To let cleanup continue:

1. Empty the recycle bin folder. The app no longer does this once the recycle bin is off, and leftover files would keep the disk full
2. In the app, go to **Settings** → **Media Management** and click **Show Advanced**
3. Clear the **Recycling Bin** field and save
4. Click **Run Now** in Capacitarr, or wait for the next run

> **Warning:** Without a recycle bin, deleted files cannot be restored. This includes files that the app replaces with an upgrade.

Cleanup is also paused if an app works but its recycle bin setting cannot be read. It continues once a run can read the setting and the recycle bin is off.

## Approval Queue

When the engine mode is set to **Approval**, items that meet deletion criteria are placed in the `approval_queue` table instead of being deleted automatically. A user must explicitly approve each item before deletion proceeds.

The approval queue is a separate table from the audit log. Items flow through a state machine: `pending` → `approved` → deleted (moved to `audit_log`), or `pending` → `rejected` (snoozed).

A manual delete on an approval-mode disk group also creates a pending approval item, marked as user-initiated. That item stays until it is approved, rejected, or otherwise resolved. Engine reconcile does not dismiss it.

### Deletions-Disabled Safety Guard

When **Deletions Enabled** is turned off in **Settings → Advanced**, approving items from the approval queue is blocked. The approve action returns a `409 Conflict` error:

> Deletions are currently disabled in settings. Enable deletions before approving items.

Re-enable **Deletions Enabled** in Advanced settings before approving queued items. This prevents accidental approvals while the system is in a safe/paused state.

### Orphan Recovery

If the container restarts while items are in the **approved** (processing) state — meaning they were approved but not yet deleted — those items are automatically reverted to **pending** on startup. They reappear in the approval queue so no items are silently lost.

This recovery also runs at the start of each engine poll cycle as an additional safety measure. The `approval_orphans_recovered` activity event is published when orphans are detected and recovered.

### Automatic Queue Clearing

When disk usage drops below the configured threshold, the approval queue dismisses engine-queued **pending** and **rejected** items. User-initiated pending items and active snoozes stay. This keeps the queue aligned with the current engine candidates without discarding a title a person already chose.

Items that have already been **approved** and are actively being processed for deletion are preserved and will complete normally.

When the threshold is breached again on a subsequent engine run, the scoring engine re-evaluates all media and populates the queue with fresh candidates based on current disk usage and media metadata.

## Real-Time Updates (SSE)

Capacitarr uses Server-Sent Events (SSE) to push real-time updates to all connected browser tabs. The SSE endpoint is `GET /api/v1/events` (authenticated).

When running behind a reverse proxy, ensure the proxy does not buffer responses for the SSE endpoint. See the [Deployment Guide](deployment.md#sse-server-sent-events-proxy-configuration) for proxy-specific configuration.

## Application Preferences

Beyond environment variables, Capacitarr has application-level preferences managed through the Settings UI or the `GET/PUT /preferences` and `PATCH /preferences/*` API endpoints. These are stored in the database and can be changed at runtime.

### Engine & Mode

| Setting | Default | Description |
|---------|---------|-------------|
| `defaultDiskGroupMode` | `dry-run` | Default execution mode for new disk groups: `dry-run`, `approval`, `auto`, `sunset` |
| `tiebreakerMethod` | `size_desc` | Tiebreaker when deletion scores are equal: `size_desc`, `size_asc`, `name_asc`, `oldest_first`, `newest_first` |
| `deletionsEnabled` | `true` | Safety guard — actual file deletions only occur when true. When false, all deletions are simulated. |
| `snoozeDurationHours` | `24` | Hours to snooze rejected approval queue items (1-720) |
| `deletionQueueDelaySeconds` | `30` | Grace period in seconds before processing queued deletions (10-300) |
| `pollIntervalSeconds` | `300` | Engine poll interval in seconds (minimum 60) |

### Sunset Mode

See the [Sunset Mode Guide](../guides/sunset-mode.md) for full documentation.

| Setting | Default | Description |
|---------|---------|-------------|
| `sunsetDays` | `30` | Countdown duration in days before sunset items are deleted (7-90) |
| `sunsetLabel` | `capacitarr-sunset` | Label/tag applied to media server items in the sunset queue |
| `savedLabel` | `capacitarr-saved` | Label/tag applied to items saved by popular demand |
| `posterOverlayStyle` | `countdown` | Poster overlay style: `off`, `countdown`, `simple` |
| `sunsetRescoreEnabled` | `true` | Score sunset queue items again on every engine run, and save those whose score dropped significantly |
| `savedDurationDays` | `7` | Days the "Saved by popular demand" marker persists (3-30) |

### Content Analytics

| Setting | Default | Description |
|---------|---------|-------------|
| `deadContentMinDays` | `90` | Minimum days in library for media to appear in dead content analytics (30-365) |
| `staleContentDays` | `180` | Days since last watch for media to appear in stale content analytics (60-365) |

### Data Management

| Setting | Default | Description |
|---------|---------|-------------|
| `logLevel` | `info` | Log level: `debug`, `info`, `warn`, `error` |
| `auditLogRetentionDays` | `30` | Days to keep audit log entries (0 = indefinite). Every dry run adds entries, so a disk in dry-run mode can fill the log quickly |
| `backupRetentionDays` | `7` | Days to keep automatic database backups (3, 7, 14, 30) |
| `sessionLifetimeDays` | `1` | Days until you have to sign in again (1, 7, 30, 90) |
| `checkForUpdates` | `true` | Enable outbound update check to GitHub (cached 6 hours) |

### Disk Group Grace Period

| Setting | Default | Description |
|---------|---------|-------------|
| `diskGroupGracePeriodDays` | `7` | Days before stale disk groups are permanently removed (0 = immediate) |

Disk groups not reported by any integration are marked **stale** rather than deleted immediately. This protects against accidental data loss when integrations are temporarily disabled or unreachable. Stale groups retain all configuration (thresholds, mode, overrides) and are automatically restored when the mount path reappears. Set to `0` to restore the legacy immediate-deletion behavior.

### Data Retention

| Data | Retention | Configuration |
|------|-----------|---------------|
| Activity events | 7 days | Fixed (not configurable) |
| Audit log entries | Configurable | `auditLogRetentionDays` preference |
| Engine run stats | 90 days | Fixed |
| Deletion records (disk, size, and time) | 90 days | Fixed |
| Metrics (raw) | 2 hours | Fixed — rolled up to hourly |
| Metrics (hourly) | 7 days | Fixed — rolled up to daily |
| Metrics (daily) | 90 days | Fixed — rolled up to weekly |
| Metrics (weekly) | 1 year | Fixed |
