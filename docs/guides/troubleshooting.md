# Troubleshooting

This guide covers common issues you may encounter when running Capacitarr and how to resolve them.

## Diagnostics Report

Go to **Settings → Diagnostics** and select **Generate report**. Capacitarr checks each enabled integration and shows a report with:

- The Capacitarr version
- Each integration's address, connection status, version, and options
- The disk space and root folders each \*arr app reports
- Your disk groups and the integrations linked to each
- Your notification channels, without their names or URLs
- Your settings and scoring weights

Use it to find problems, and include it when you [open an issue](https://github.com/Ghent/capacitarr/issues). The checks only read data. The report is not sent anywhere: read it, then select **Copy**.

API keys, passwords, and tokens are never included, and public addresses are hidden. Folder paths and local addresses, such as `http://sonarr:8989`, are included because they are often the cause of a problem. Custom rules are not included, so describe any rule that matters to your problem.

## Forgotten Password

Open a terminal on the computer that runs Capacitarr. While the container is running, run this command. Replace `CONTAINER_NAME` with the name of your Capacitarr container, which is usually `capacitarr`:

```bash
docker exec -it CONTAINER_NAME capacitarr reset-password
```

The command shows your username and asks for the new password twice. Nothing appears while you type. It signs out all sessions and leaves your API key and settings unchanged.

If you see "Too many requests" when you sign in, wait 15 minutes or restart the container.

## Integration Connection Failures

### Symptoms

- "Connection failed" when testing an integration
- Integration shows an error status on the dashboard
- Activity feed shows `integration_test_failed` events

### Common Causes

- **Wrong URL:** Ensure the URL includes the protocol (`http://` or `https://`) and port number. For example: `http://sonarr:8989`, not `sonarr:8989`.
- **Invalid API key:** Verify the API key matches the one in your \*arr app's Settings → General → API Key.
- **Network issues:** Ensure Capacitarr can reach the \*arr app. If both run in Docker, they must be on the same Docker network or use the correct container hostname.
- **SSL certificates:** If using HTTPS with self-signed certificates, the connection may fail due to certificate verification. Consider using HTTP for internal Docker networking.

### Diagnosis

1. Generate a [diagnostics report](#diagnostics-report). It shows the reason for each failed connection, such as a DNS failure, a refused connection, or a rejected API key
2. Check the Activity Feed for `integration_test` and `integration_test_failed` events
3. If the reason is not clear, enable debug logging (Settings → Log Level → Debug) and test the integration again
4. On startup, Capacitarr runs a self-test against all enabled integrations — check the container logs for the results:

```bash
docker logs capacitarr | grep -i "integration"
```

## Disk Groups Not Appearing

### Symptoms

- Dashboard shows no disk groups
- Disk usage chart is empty
- No threshold configuration is available

### Common Causes

- **No integrations synced:** Disk groups are discovered from \*arr root folder paths during engine runs. If the engine hasn't run yet, no disk groups exist.
- **Integration not enabled:** Disabled integrations are skipped during sync — ensure at least one integration is enabled.
- **Root folder mismatch:** The \*arr app's root folder path must correspond to a real mount point that Capacitarr can detect via the \*arr disk space API.

### Resolution

1. Ensure at least one \*arr integration is enabled and connected (Settings → Integrations)
2. Trigger an engine run using the **Run Now** button on the dashboard
3. Check that your \*arr app has root folders configured (Settings → Media Management in Sonarr/Radarr)
4. Verify the Activity Feed shows `engine_complete` events — disk groups are populated as a side effect of engine runs
5. Generate a [diagnostics report](#diagnostics-report) and compare the disk space and root folders each app reports with your disk groups. Each root folder must be inside one of the reported disks

## Notifications Not Sending

### Symptoms

- Discord/Apprise channels configured but no messages received
- Test notification works but cycle digests don't arrive
- Activity feed shows events but external channels are silent

### Common Causes

- **Channel not enabled:** Ensure the channel's "Enabled" toggle is on in Settings → Notifications
- **Notification level too low:** Each channel has a notification level (Off, Critical, Important, Normal, Verbose). If the level is too restrictive, lower-priority events will be filtered out. Check the channel's notification level and per-event advanced overrides in Settings → Notifications.
- **Invalid webhook URL:** The webhook URL may have been revoked or changed in Discord. For Apprise, verify the server URL is correct. Use the Test button to verify.
- **Rate limiting:** Discord may rate-limit rapid webhook calls. If many notifications fire in a short window, some may be delayed or dropped.

### Diagnosis

1. Use the **Test** button on the channel configuration to verify the webhook/server works
2. Check the Activity Feed for `notification_sent` or `notification_delivery_failed` events
3. Verify subscription toggles match the events you expect to receive

See [notifications.md](notifications.md) for the full notification setup guide.

## Apprise Connection Issues

### Symptoms

- Apprise channel test fails with a connection error
- Notifications are not delivered to any Apprise-configured service

### Common Causes

- **Apprise server not running:** Verify the Apprise container is running and healthy: `docker ps | grep apprise`
- **Wrong server URL:** The URL must include `/notify/` and your key (e.g., `http://apprise:8000/notify/capacitarr`), see [Apprise URL Format](notifications.md#apprise-url-format)
- **Network isolation:** If Capacitarr and Apprise are in different Docker networks, they cannot communicate. Ensure both containers are on the same Docker network.
- **Tags misconfigured:** If no notification URL on the Apprise server matches, Apprise rejects the message. Without tags in Capacitarr, only notification URLs without a tag receive it. Enter the tag `all` to send to all of them.

### Diagnosis

1. Verify the Apprise server is reachable from the Capacitarr container:

```bash
docker exec capacitarr wget -qO- http://apprise:8000/status
```

2. Check Apprise server logs for errors:

```bash
docker logs apprise
```

3. Test the Apprise API directly. Replace `capacitarr` at the end with your key:

```bash
docker exec capacitarr wget -qO- --post-data='{"title":"Test","body":"Hello","type":"info"}' \
  --header='Content-Type: application/json' http://apprise:8000/notify/capacitarr
```

| Error | Meaning |
|---|---|
| 404 | Nothing is saved under this key, or the address is wrong |
| 405 | `/notify/` and the key are missing |
| 424 | No notification URL matches the tags, or the service behind it did not accept the message |

## Settings Import Failures

### Symptoms

- Settings import returns an error
- Imported settings are incomplete or missing sections

### Common Causes

- **Version mismatch:** The export file may have been created by a different version of Capacitarr with an incompatible schema. Check the `version` field in the export JSON.
- **Malformed JSON:** The export file may have been corrupted or manually edited incorrectly. Try re-exporting from the source instance.
- **Section not in export:** If the export was created with specific sections only (e.g., rules only), other sections will not be available for import.
- **Missing credentials:** After importing integrations or notification channels, API keys and webhook URLs must be re-entered manually — they are stripped from exports for security.

### Resolution

1. Verify the export file is valid JSON: `cat capacitarr-settings.json | jq .`
2. Check the `version` and `appVersion` fields match your Capacitarr version
3. After import, navigate to Settings → Integrations and re-enter API keys for each imported integration
4. Navigate to Settings → Notifications and re-enter webhook URLs for each imported channel

## Engine Not Running

### Symptoms

- Dashboard shows no recent engine runs
- Items are not being evaluated or flagged
- Activity feed has no `engine_start` events

### Common Causes

- **No integrations:** The engine needs at least one enabled \*arr integration to run. Without integrations, there's nothing to evaluate.
- **Poll interval:** The engine runs on a schedule (default: every 5 minutes). If you just started Capacitarr, wait for the first poll cycle.
- **Previous run still active:** Only one engine run can execute at a time. A run lasts until everything it queued is deleted, which can take a while. Until then, scheduled runs are skipped and **Run Now** says that a run is already in progress. Deletions that you start or approve yourself also hold back the next run.

### Resolution

1. Verify at least one integration is connected (Settings → Integrations)
2. Use the **Run Now** button on the dashboard to trigger an immediate evaluation
3. Check the Activity Feed for `engine_start` and `engine_complete` events
4. Check container logs for errors:

```bash
docker logs capacitarr | grep -i "engine\|poller"
```

## Items Not Being Deleted

### Symptoms

- Engine runs show flagged items but nothing is deleted
- The history shows **Dry-Delete** or **Failed** instead of **Deleted**
- Freed bytes are always zero

### Common Causes

- **Dry-run mode:** The default execution mode is **dry-run**, which simulates deletions without actually removing files. This is a safety measure for new installations.
- **Deletions disabled:** The safety guard toggle ("Deletions Enabled") may be off. Even in auto mode, deletions won't execute if this toggle is disabled.
- **Approval mode:** In approval mode, flagged items are queued for manual review instead of being auto-deleted. Check the Approval Queue for pending items.
- **Cleanup is paused:** Apps at the same path report different disk sizes or free space, or one of them reports no size. The disk's card on the **Rules** page shows a warning until you [choose the disk of each app](../getting-started/configuration.md#apps-with-the-same-mount-path).
- **An app has its recycle bin on:** Deleted files would still take up space, so cleanup of every disk that the app uses is paused. See [Recycle Bins](../getting-started/configuration.md#recycle-bins) for how to turn it off.
- **A service is down:** An "always keep" rule or collection deletion needs data that a service, such as Seerr or Plex, did not provide. Cleanup of all disks is paused, because protected media could be deleted. The disk cards on the **Rules** page say what is missing. See [When a Service Is Down](scoring.md#when-a-service-is-down).
- **A deletion was not confirmed:** An app has not finished deleting files after 5 minutes without progress. Cleanup of that disk is paused, because its usage may be about to change. It continues once the files are gone, or after a restart of Capacitarr. Check the app's own log, for example for missing file permissions. If you are sure that nothing is being deleted anymore, use **Resume anyway** on the disk's card on the **Rules** page.

### Resolution

1. Check the per-disk-group execution mode on the **Rules** page. Each disk group has its own **Mode** column — new installations default all groups to `dry-run`
2. To enable deletions, change the disk group mode to `auto` (or `approval` / `sunset` depending on your workflow)
3. If switching to auto mode, verify the "Deletions Enabled" safety guard is toggled on in **Settings → Preferences**
4. If in approval mode, navigate to the dashboard Approval Queue and approve/reject pending items
5. After changing modes, use **Run Now** to see the effect immediately. Saving settings does not start a run

> **Note:** Since v3.0, execution mode is configured **per disk group** on the Rules page — not in Settings → Preferences. The global `defaultDiskGroupMode` preference only sets the default mode assigned to newly auto-discovered disk groups.

## SSE Connection Issues

### Symptoms

- Dashboard shows a "Disconnected" or "Reconnecting" banner
- Real-time updates are not appearing (activity feed stops updating)
- Manual page refreshes are required to see new data

### Common Causes

- **Reverse proxy buffering:** nginx and some other proxies buffer HTTP responses by default, which breaks Server-Sent Events streaming. See [deployment.md](../getting-started/deployment.md#sse-server-sent-events-proxy-configuration) for proxy configuration.
- **Proxy timeouts:** Long-lived SSE connections may be terminated by proxy read timeouts. Set `proxy_read_timeout` to a high value (86400s) for the SSE endpoint.
- **Cloudflare buffering:** Cloudflare's free plan buffers HTTP responses, causing SSE latency. Use DNS-only mode for the SSE path.

### Resolution

1. Check your reverse proxy configuration — ensure response buffering is disabled for `/api/v1/events`
2. The client automatically reconnects with exponential backoff — if the banner disappears on its own, the issue was transient
3. See the [SSE proxy configuration](../getting-started/deployment.md#sse-server-sent-events-proxy-configuration) section in the deployment guide

## Container Unhealthy With BASE_URL

### Symptoms

- `docker ps` shows the Capacitarr container as `unhealthy`
- The UI still loads at the subdirectory URL
- Healthcheck logs show `404` for `/api/v1/health`

### Common Causes

- **Healthcheck path ignores `BASE_URL`:** When `BASE_URL=/capacitarr/`, the app serves health at `/capacitarr/api/v1/health`. A probe of `/api/v1/health` fails.
- **Custom Compose healthcheck:** Overriding the image healthcheck with a hardcoded unprefixed URL bypasses `/app/healthcheck.sh`.

### Resolution

1. Use the image healthcheck, or set Compose to `test: ["CMD", "/app/healthcheck.sh"]`
2. Confirm `BASE_URL` is set on the container, not only in a reverse proxy
3. Probe the prefixed path from inside the container, for example `wget -qO- http://localhost:2187/capacitarr/api/v1/health`

## Debug Logging

To enable verbose logging for diagnosis:

1. Navigate to **Settings** → **Log Level**
2. Set to **Debug**
3. Reproduce the issue
4. Check container logs:

```bash
docker logs capacitarr
```

5. For real-time log streaming:

```bash
docker logs -f capacitarr
```

6. Remember to set the log level back to **Info** after debugging — debug logs are verbose and will increase log volume significantly

Debug logging includes detailed information about:

- Integration API requests and responses
- Engine evaluation decisions and scoring
- Notification dispatch and delivery
- SSE connection lifecycle
- Database queries (when `DEBUG=true` environment variable is set)
