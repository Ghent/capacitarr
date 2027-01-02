# Sunset Mode

Sunset mode is a two-threshold countdown system that gives media a grace period before deletion. When disk usage crosses the sunset threshold, candidates enter a queue with a configurable countdown timer. During the countdown, labels and poster overlays notify household members that content is scheduled for removal. If usage spikes past the critical threshold, items are escalated to immediate deletion.

## How It Works

Sunset mode uses two thresholds on each disk group to control the deletion lifecycle:

- **Sunset threshold** (`sunsetPct`) -- when disk usage exceeds this percentage, the engine adds scored candidates to the sunset queue with a countdown timer (default: 30 days).
- **Critical threshold** (`thresholdPct`) -- when disk usage exceeds this percentage, items in the sunset queue are escalated to immediate deletion, bypassing the remaining countdown. Escalation processes expired items first, then highest-score items, freeing only enough space to reach the target.

The sunset threshold must be lower than the target threshold (`targetPct`). This ordering ensures the countdown window begins before the disk group would otherwise trigger cleanup.

```mermaid
flowchart TD
    POLL["Engine polls disk usage"]
    CHECK_SUNSET{"Usage > sunsetPct?"}
    CHECK_CRITICAL{"Usage > thresholdPct?"}
    SCORE["Score and rank media items"]
    QUEUE["Add candidates to sunset queue<br/>with countdown timer"]
    LABEL["Apply labels and poster overlays"]
    COUNTDOWN["Countdown"]
    EXPIRED{"Countdown expired?"}
    CHECK_ITEM{"Still a candidate?"}
    SAVED["Saved"]
    DELETE["Hand to DeletionService"]
    ESCALATE["Escalate: force-expire items<br/>highest score first"]
    SAFE["No action needed"]

    POLL --> CHECK_SUNSET
    CHECK_SUNSET -->|"No"| SAFE
    CHECK_SUNSET -->|"Yes"| CHECK_CRITICAL
    CHECK_CRITICAL -->|"No"| SCORE
    SCORE --> QUEUE
    QUEUE --> LABEL
    LABEL --> COUNTDOWN
    COUNTDOWN --> EXPIRED
    EXPIRED -->|"No"| COUNTDOWN
    EXPIRED -->|"Yes"| CHECK_ITEM
    CHECK_ITEM -->|"No"| SAVED
    CHECK_ITEM -->|"Yes"| DELETE
    CHECK_CRITICAL -->|"Yes"| ESCALATE
    ESCALATE --> CHECK_ITEM
```

## Enabling Sunset Mode

Sunset mode is configured per disk group:

1. Navigate to the **Dashboard**
2. Click on the disk group you want to configure
3. Change the **Mode** to **Sunset**
4. Set the **Sunset Threshold** (`sunsetPct`) -- this must be below the target threshold (`targetPct`)
5. Save the disk group

The sunset threshold defines when the countdown queue begins filling. For example, with `sunsetPct` at 70% and `targetPct` at 80%, the engine starts queuing items when usage crosses 70% and deletes expired items to bring usage below 80%.

If usage later falls back below the sunset threshold, existing sunset holds stay. The countdown promise is kept unless usage reaches the critical threshold or a person cancels the hold.

A manual delete on a sunset-mode disk group creates a sunset hold with the same countdown. It does not delete the title immediately. If the title is already held, the manual delete leaves that hold in place.

Changing a disk group out of sunset cancels that group's sunset holds and restores labels and posters. It does not convert those holds into live deletions.

## Sunset Queue

The sunset queue holds all items that are scheduled for future deletion. Each item has a `deletionDate` calculated from the time it entered the queue plus the configured `sunsetDays` countdown.

Items in the queue are still on the disk, so an engine run counts them when it works out how many more to add. It counts them even if other items have a higher score by now: an item that is on the countdown stays there unless it is [saved](#saved-by-popular-demand). The engine therefore may not add the items with the highest scores while others are waiting.

Items that will not be deleted do not count, so the next ones are added instead. This applies to items that are saved, snoozed, protected by a rule, or no longer in Radarr or Sonarr. If Radarr or Sonarr is offline, its items in the queue still count.

### Queue States

| Status | Description |
|--------|-------------|
| `pending` | Item is in the countdown period. Labels and poster overlays are active. |
| `saved` | Item was rescued by an engine run, because its score dropped significantly or it is protected now. |
| `expired` | The item was handed to the deletion queue, because its countdown reached zero or usage reached the critical threshold. |

### When an Item Is Not Deleted

An item stays in the sunset queue until its media is deleted. If that does not happen, the reason decides what comes next:

| What happened | Result |
|---------------|--------|
| The deletion failed, for example because Radarr was offline | The next engine run tries again if the countdown has ended or usage is at the critical threshold. |
| It could not be added to the deletion queue, for example because an earlier deletion of it is still finishing | The next engine run tries again. At the critical threshold, nothing else is deleted instead, and the activity feed shows how much space is still missing. |
| You cancelled or snoozed it in the deletion queue, or cleared that queue | The item leaves the sunset queue. Its original poster is restored and the sunset label is removed. |
| You added a rule that protects it | The item stays in the sunset queue, and the next engine run saves it. |
| You rescheduled it in the sunset queue | The item stays in the sunset queue until its new date. |
| Deletions were turned off | The item stays in the sunset queue and is deleted after you turn deletions on again. |
| Capacitarr stopped before deleting it | The deletion is not resumed. The next engine run checks the item again. If the deletion may already have started, the item gets a new full countdown instead. |

Cancelling does not protect an item forever. A later engine run can pick it again, with a new full countdown. A snoozed item is not picked until the snooze ends. To protect an item permanently, use a rule. Rescheduling does not stop an escalation either: if usage is at the critical threshold, the item can be deleted before its new date.

### Checks Before Deletion

The engine run deletes items whose countdown has ended. Before it deletes any sunset item, also when usage is at the critical threshold, it checks the item against current data:

- An item that a rule protects now is saved instead.
- A snoozed item is not deleted.
- If an enabled app or media server cannot be reached, expired items wait for the next run.
- If data is missing that decides whether media is protected, nothing is deleted, not even at the critical threshold. See [When a Service Is Down](scoring.md#when-a-service-is-down).

Rules are checked once more right before each item is deleted, in every mode. An "always keep" rule that you add while items wait in the deletion queue therefore still protects them.

### Management Actions

| Action | Description |
|--------|-------------|
| **Cancel** | Remove a single item from the queue. Restores the original poster and removes the sunset label. If the item is waiting in the deletion queue, that deletion is cancelled too. |
| **Reschedule** | Change the deletion date for a single item. If the item is waiting in the deletion queue, that deletion is cancelled and the item waits for the new date. Once its media is being deleted, it can no longer be rescheduled. |
| **Clear All** | Cancel all items in the queue, including those waiting in the deletion queue. Restores all posters and removes the sunset label from all items. |

## Media Server Labels

Labels are automatically applied to items in the sunset queue so they are visible in Plex, Jellyfin, and Emby. Capacitarr uses the `LabelManager` capability on each connected media server to add and remove labels.

| Label | Default Value | When Applied |
|-------|---------------|-------------|
| **Sunset label** | `capacitarr-sunset` | When an item enters the sunset queue |
| **Saved label** | `capacitarr-saved` | When an item is saved |

Labels are removed when items are cancelled or when the saved marker duration elapses. They stay on an item that is waiting to be deleted. Your own labels are never changed.

Custom rules see these labels like any other. That only matters for a "Media Server Label" rule if it names one of them, but the deprecated "Has Label" field matches any label. A "Has Label" rule that always keeps media can therefore keep everything in the queue. See [Media Server Labels](scoring.md#media-server-labels).

The **Refresh Labels** action re-applies the sunset label to any pending queue items where label application previously failed (e.g., due to missing media server mappings). It only targets items with `labelApplied = false`.

If the sunset label string is changed in settings, Capacitarr automatically migrates all existing labels -- removing the old label and applying the new one across all queued items in all enabled media servers.

## Poster Overlays

Poster overlays modify the item's poster image on connected media servers to visually indicate the upcoming removal. Three styles are available:

| Style | Behavior |
|-------|----------|
| `off` | No poster modification. |
| `countdown` | Overlays "Leaving in X days" on the poster, updated as the countdown progresses. |
| `simple` | Overlays "Leaving soon" on the poster (static text, no countdown number). |

If a poster cannot be downloaded within 30 seconds, the item goes on the countdown without an overlay. The daily cleanup job tries again.

Original posters are cached in `/config/posters/originals/` before any overlay is applied. The original is restored when an item is cancelled or when the saved marker duration elapses. The overlay stays on an item that is waiting to be deleted.

### Poster Actions

| Action | Description |
|--------|-------------|
| **Refresh Posters** | Re-generates overlay images for all active sunset queue items. Useful after changing the poster overlay style. |
| **Restore All Posters** | Emergency action that restores all original posters from the cache. Does not remove items from the queue. |

## Saved by Popular Demand

Items that have gained new activity since entering the sunset queue are saved instead of deleted.

When `sunsetRescoreEnabled` is true (the default), every engine run scores the items in the sunset queue again. If an item's current score drops below 50% of its original score at queue time -- indicating significant new activity such as someone watching the content -- the item is transitioned to `saved` status instead of continuing the countdown.

Saved items receive the following treatment:

- The sunset label is replaced with the saved label (`capacitarr-saved` by default)
- If poster overlays are active, the countdown overlay is replaced with a "Saved" badge
- A `SunsetSavedEvent` is published for notification routing

The saved marker persists for `savedDurationDays` (default: 7 days). After this period, the daily cleanup job removes the saved label, restores the original poster, and deletes the queue entry. The item returns to its normal state and may re-enter the sunset queue on a future engine cycle if conditions are met.

## Configuration Reference

All sunset-related settings are configured in **Settings** on the General page under the Sunset Settings card.

| Setting | Default | Description |
|---------|---------|-------------|
| `sunsetDays` | 30 | Countdown duration in days. Selectable values: 7, 14, 21, 30, 45, 60, 90. |
| `sunsetLabel` | `capacitarr-sunset` | Label/tag applied to items in the sunset queue on connected media servers. |
| `savedLabel` | `capacitarr-saved` | Label/tag applied to saved items. |
| `posterOverlayStyle` | `countdown` | Poster overlay style: `off`, `countdown`, or `simple`. |
| `sunsetRescoreEnabled` | `true` | Score the items in the sunset queue again on every engine run. When an item's score drops significantly, it is saved instead of deleted. |
| `savedDurationDays` | 7 | Days the "Saved" marker persists before auto-cleanup. Selectable values: 3, 5, 7, 14, 30. |
| `sunsetPct` | *(per disk group)* | Usage percentage that triggers the sunset countdown. Must be less than `targetPct`. Configured on each disk group, not globally. |

## API Endpoints

All sunset queue endpoints are under `/api/v1/sunset-queue`. See the API reference for full request/response schemas.

| Method | Path | Description |
|--------|------|-------------|
| GET | `/sunset-queue` | List all sunset queue items |
| DELETE | `/sunset-queue/:id` | Cancel a sunset queue item |
| PATCH | `/sunset-queue/:id` | Reschedule the deletion date |
| POST | `/sunset-queue/clear` | Cancel all sunset queue items |
| POST | `/sunset-queue/refresh-labels` | Re-apply labels to unlabeled items |
| POST | `/sunset-queue/refresh-posters` | Re-generate poster overlays |
| POST | `/sunset-queue/restore-posters` | Restore all original posters |
