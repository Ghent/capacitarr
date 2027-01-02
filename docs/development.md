# Development Notes

## Execution Mode Architecture

Execution mode (dry-run, approval, auto, sunset) is configured **per-disk-group** on the Rules page. Each disk group has its own `Mode` field that governs how the engine acts on candidates within that group.

The four modes are presets of one shared machine, not four engines. Every group measures disk, then scores, filters, and expands collections the same way. The preset only chooses the sink: simulate, approval hold, live delete, or sunset hold.

The `DefaultDiskGroupMode` field on `PreferenceSet` serves only as a **template for newly auto-discovered disk groups**. When the poller discovers a new mount path and creates a `DiskGroup` record, the group inherits the current `DefaultDiskGroupMode` value. After creation, the group's mode is independent of the global preference.

### Key invariants

- Route handlers and orchestrators must never use `prefs.DefaultDiskGroupMode` for runtime decisions about existing groups. Always resolve the mode from the disk group itself.
- The only valid uses of `DefaultDiskGroupMode` are:
  1. `DiskGroupService.Upsert()` — setting mode on newly created groups
  2. Fallback paths where no disk group association exists (e.g., a manual delete for an integration that has no disk group). A hold whose disk group was deleted is refused, not deleted under the default
  3. Backup/restore compatibility
- The worker stats API returns `diskGroupModes` (a JSON map of group ID → mode) rather than a single global mode string.
- SSE events (`engine_start`, `engine_complete`) carry `diskGroupModes` for real-time UI updates.
- Dry-run and the other presets must be able to select the same candidates for the same library, weights, and rules. Preview is not dry-run: preview scores the library for the UI, while dry-run admits only after the group is at its evaluate threshold.
- Hold identity is `(disk_group_id, integration_id, external_id)`, never title plus type. This covers approval and sunset holds, snoozes, and queued deletions. Use `db.ItemKey` within one disk group and `db.HoldKey` across groups.
- Save an approval before queueing its deletion, so nothing is deleted without a saved approval. If queueing fails, set the item back to pending. `RecoverOrphans` resets approved items at startup.
- An approved item stays approved until its deletion ends. If the media was not deleted, the item goes back to pending (`DeletionService.settle`). A stuck deletion keeps its approval, because the app may still delete the media. An engine run must not add an item again while it is approved, or it could be approved twice.
- Approval reconcile and below-threshold clearing must keep `user_initiated` holds and active snoozes. Engine-queued pending/rejected items may be dismissed. Both happen after all disk groups were evaluated (`Orchestrator.SettleApprovals`), because a run on one disk can add items to the queue of another.
- An integration can be on several disk groups. Resolve an item's group with `DiskGroupService.ResolveForItem`, which looks up its path in the library, never from the integration alone.
- Manual delete follows the group's authorization: approval creates a `user_initiated` hold, sunset creates a sunset hold, auto deletes live, dry-run simulates.
- Reaping a disk group dismisses all of its approval holds.
- A mode change runs exit compensation, then the next engine run admits under the new preset. Exit never converts holds into live deletes.
- Leaving sunset cancels that group's sunset holds and restores labels and posters. Leaving approval dismisses engine-queued pending/rejected items and keeps `user_initiated` holds and snoozes.
- Match media across apps by `integrations.TMDbKey`, never by the TMDb number alone. TMDb numbers movies and shows separately, so a movie and a show can have the same number. Seasons and episodes also have numbers of their own: Sonarr gives a season the number of its show, but media servers do not, so look up the show of an episode by its media server ID.
- A declined Seerr request does not count as a request.
- Data from other services is all or nothing. If a client cannot load all plays, requests, collections, labels, or watchlists, it returns an error, never the part that it got. Media would otherwise look unwatched or unlabeled. The only exception is a Plex token that may not read the history or the accounts (401, 403, or 404), because that never changes. Capacitarr then uses the plays of the token's owner, or account IDs instead of names.
- Data that an integration could not provide never counts as "no". `EnrichmentStats.Missing` lists it, and the scoring leaves out a factor if no integration has its data. If an "always keep" rule or collection deletion needs it (`services.NeededData`), `DiskGroup.MissingData` pauses every group. One failed integration is enough, because each knows different plays and requests. The pause ends with the first run that gets the data; the user cannot resume it.
- If an app does not answer, its own media cannot be deleted, so that alone does not pause the others. The exception is collection deletion for a media server: a collection can contain protected items of that app.
- If only some media of an app cannot be judged, `GetMediaItems` returns the rest with a `PartialMediaError`, and the run skips the items that are left out. Never fill the gap with other data: without the dates of its episode files, a new season would look as old as its show. The rule for apps that do not answer also applies here, so collection deletion for a media server pauses the cleanup.
- A new rule field that an enricher fills in must be added to `engine.RequiredData`. `TestRequiredData_CoversEveryRuleField` fails if one is missing.
- Rules with a deprecated field keep working, because an "always keep" rule that stops matching no longer protects anything. `RulesService.GetFieldDefinitions` leaves the field out, `GetRuleContext` adds it for a rule that uses it, and the rule list shows a warning (`isDeprecatedField`). Keep the field in `TestRequiredData_CoversEveryRuleField`.
- Plex leaves labels out of its library list, so `PlexClient` asks for the items with each label. Base sample data for tests on real answers, or a mistake like #254 goes unnoticed.
- `IntegrationService` keeps the plays from Tracearr in memory (`TracearrHistory`), because a long history takes hundreds of requests. Later runs only read new plays. All of them are read again after a restart, once a day, and whenever Tracearr's total does not match. Requests are limited to 500 per minute, because Tracearr refuses more than 1,000.
- Only one engine run at a time, and it lasts until the deletion queue is empty (`EngineService.BeginRun`, `DeletionService.Busy`). Otherwise the next run sees the old disk usage and frees the same space again. This includes deletions that the user started.
- Runs start at startup, on schedule, or from **Run Now**. Saving settings never starts one.
- All deletions go through `DeletionService`. Integrations delete the files first and remove the item only after the app confirmed that. The apps answer a request to delete a whole item before its files are gone, and do not report failures. Do not resend a request to delete files, because the app may still be working on the first one.
- If an app makes no progress for 5 minutes, the group gets a `StuckDeletion`, which pauses it like `AwaitingDiskChoice` does. Check `DiskGroup.Paused()`, which covers every kind of pause. A group in dry-run mode is never paused, because a dry run deletes nothing. Each run checks whether the files are gone by now. The user can also resume. The pause is only kept in memory.
- `DiskGroup.RecycleBins` pauses every group that an integration with a recycle bin uses, not only that integration. Files in the bin still take up space, so the disk stays full and each run would delete more. If only that integration were paused, all deletions would fall on the others. A bin on another disk counts too, because we cannot always tell where it is.
- Each run reads the recycle bin settings before it selects anything (`RecycleBinReporter`), and nothing checks them again during the run. If the setting cannot be read, that counts as on, but only if the integration's media could be loaded. An offline integration must not pause the others. Only a run that sees the bin off ends this pause; the user cannot resume it. Deletions that the user starts or approves still run, with a warning.
- The audit log is append-only. Never update an entry, not even for dry runs, because that loses what happened when. A live deletion appends a second entry with its result.
- Every audit log entry has the app and the ID of its item, because titles are not unique. Group entries by those. Entries from before v4.2.2 and of removed apps do not have both, so only they are grouped by title.
- Never resume deletions after a restart. The first run decides from current data.
- Engine runs handle expired sunset holds. `SunsetService.Review` checks holds against current rules, snoozes, and scores before any of them is deleted, including early releases. If data for an expired hold is missing, it waits.
- A sunset hold handed to the deletion queue is claimed (`expired_at` is set), and scans skip claimed holds. Every way a job can end must settle the claim: remove the hold if the media was deleted or the user cancelled, release it otherwise. `SunsetService.RecoverClaims` covers crashes.
- A cancelled deletion stays in the queue until the worker finishes it. A new job for the same item replaces it, or gets `ErrDeletionBusy`; never drop it without an error. If the user cancelled or snoozed that very item, an engine run may not queue it again until the cancelled job is finished.
- The sunset queue decides whether a hold may be deleted. The deletion worker checks that the hold is still claimed right before it deletes.
- The deletion worker checks every item against the current "always keep" rules right before it deletes, including items that the user deleted or approved (`ProtectionChecker`). If the rules cannot be loaded or the item is not in the library data, it does not delete. It does not look for new watch activity.
- That check uses `PreviewService.Library`, the library data of the last run that had all the data to protect media, because queued items may only have a title and an ID. If there was none since the start and a rule needs what is missing, the worker does not delete. This data must outlast a rule change, which clears the preview cache. The check must not protect more than the engine does when it selects items, or each run would queue the same items again.
- Turning deletions off or rescheduling an item must not consume its sunset hold. Both release the hold, unlike clearing the deletion queue.
- Sunset keeps existing holds when usage falls below the sunset threshold. Escalation happens only at the critical threshold.
- An item belongs to one disk group: the most specific mount that holds its path, matched by whole directory names. If several disks have that path, the disk that the user chose for the item's integration decides. Use `db.DiskLayout.DiskOf`, never a string prefix or the path alone. An integration without a choice on such a path belongs to no group.
- If an integration has media under a mount path that only another one reports, it uses that path too, with the numbers of its own disk. The two are then compared like integrations that report the same path. `assignDisks` in the poller does this. Never match an integration only to the paths it reports itself: two paths on one disk would become two groups that each free the full amount.
- `DiskGroup.AwaitingDiskChoice` pauses everything that Capacitarr does by itself on a group, because its integrations report different numbers, or only some of them report a size, and may be on different disks. Code that deletes without the user asking for that item must respect it. Only the user's answer clears it. Deletions that the user starts or approves still run, and so do dry runs.
- `DiskGroupService.ChooseDisks` stores that answer. A disk whose integrations change goes to dry-run, loses its custom size, and drops its queues. Snoozes and `user_initiated` approval items move with their integration. An answer that changes nothing keeps everything.
- Backups name integrations by type and name. `BackupService` restores disk choices only if every integration at the path matches, and never guesses. Otherwise it skips the path, because thresholds could end up on the wrong disk.
- Use `DiskID.String()` when a message names a disk, because the path alone may mean several.
- A show that has season items is never a candidate, even if its seasons are protected or snoozed. Remove such shows before scoring or selecting anything. To delete whole shows, the seasons are removed instead ("show level only", or a linked sunset group). Match seasons to shows by ID, because titles are not unique.
- Collection members can be on several disks. The collection is deleted only if every one of those disks is in the same mode as the disk being cleaned and none is paused. Otherwise the whole collection is skipped, never just some members. Each member is queued under its own disk group, and only sizes on the disk being cleaned count toward its target.
- Collection deletion is turned on for each integration, and several can have a collection with the same name. `MediaItem.CollectionSources` lists all of them. An item is only a member if one that has collection deletion turned on has it in that collection, both when a run looks up the members (`Orchestrator.isMember`) and right before a deletion (`deletedTogether`). Collections with the same name are still treated as one if it is on for both integrations.
- If a collection is kept, all of its items stay. A collection that shares one of them is then kept too (`Orchestrator.mustKeep`). Check rules and collections with the item from the library, because the *arr apps do not have the data from other apps.
- A run goes through the candidates by score until it has selected enough. Skipped items do not count toward the target: snoozed items, items in a collection that is kept, and items that sunset mode saved. Items that failed do count, because the next run tries them again.
- Items that already wait for approval count when the run comes across them. If they did not, each run would add more items until the whole library is in the queue.
- Items on the sunset countdown count wherever they are on the list, because they stay on it if their score drops a little. Their size is subtracted before the run selects anything (`waitingBytes`), so sunset mode may select other items than the other modes. Items that are saved, snoozed, protected, or gone do not count. If an app could not list all its media (`Disks.Unloaded`), its waiting items count even if they are not found.
- If the disk is critically full and a waiting item cannot be queued for deletion, its size still counts (`SunsetRelease.FailedBytes`), and nothing else is deleted for it. The space is reported as missing in `TargetNotReachedEvent`.
- If a run cannot free enough, it logs that and publishes `TargetNotReachedEvent`.
- Approval and sunset stay in separate tables. Do not add a fifth mode pill.

## Database changes

- Only the numbered migrations in `backend/internal/db/migrations/` change the schema. Do not add schema changes to startup code. Startup only checks the database, and stops if a table or column is missing.
- Do not edit a migration that has been released, except for its comments. Databases that already ran it would not get the change. Add a new migration instead.
- Write migrations in SQL. Use Go only for logic SQL cannot express, such as renaming a column only if it exists. See `00025_rename_execution_mode.go`.
- Default preferences are declared on the `PreferenceSet` model. A migration that adds a preference must use the same default. The seed code must not repeat them.
- Keep every migration that has been released, and do not merge them into one. Users can upgrade directly from any version since 2.0.0, and the app runs each migration their database does not have yet.
- Tests create their database with `dbtest.New`. It runs the real migrations once per package and gives each test its own copy, so tests get what a new install has. Do not create a test database from a schema file, because it could differ from the migrations. Only the tests in `backend/internal/db/` run the migrations themselves.

## Database errors

A failed query must not look like empty data, "not found", or a successful write.

- Check `.Error` on every GORM call. `errcheck` cannot see these, so the lint rule in `backend/ruleguard/` reports ignored results. It cannot tell whether a checked error is handled correctly.
- Only `gorm.ErrRecordNotFound` means that a row does not exist. Return the service's not-found error for it and wrap any other error. Create a row in an upsert only after `ErrRecordNotFound`.
- If a decision to delete depends on a failed read, do not delete. The engine skips the item, integration, or disk group until the next run, and the deletion worker fails the job.
- To return the stored row after a write, reload it in the same transaction, so an error means that nothing changed. Publish events after the commit. Inside a transaction use only `tx`: SQLite has one connection, so using `s.db` there deadlocks.
- Best-effort work may log a failure and continue. Say so in a comment.
- Use `dbtest.Fail` to make a table's reads or writes fail in a test.

## Test lab

The test lab has fake media services that behave like the real ones, so deletions can be tested without risking media. The fakes keep state: a delete removes the item and frees space on a fake disk. Use the lab for any change to what gets deleted, when, or how.

**In Go tests**, build a `testlab.Lab` or use a predefined scenario, and start it with `labtest.Start`. Tests then cover the real HTTP requests. Check `lab.Requests(testlab.Changes)` to prove that nothing else was touched. See `backend/internal/integrations/testlab_test.go`.

**By hand**, run a real container against the same fakes:

```bash
make lab:up                                       # shared disk, approval mode
make lab:up SCENARIO=different-disks MODE=auto    # deletes right away
make lab:logs                                     # what Capacitarr deleted
make lab:reset MODE=sunset                        # start over without rebuilding
make lab:scenarios
make lab:down
```

The lab is at `http://localhost:2188`. The command prints the sign-in. Its Capacitarr has no route to the internet or your LAN, and keeps its database in memory, so it is safe next to the dev container.

The predefined scenarios start above the critical threshold. In sunset mode, some items are therefore deleted right away instead of after a countdown.

Keep these rules when extending `backend/internal/testlab/`:

- Follow the upstream source of the real service, not our client. Copy its quirks, such as Sonarr ignoring unknown parameters. Do not reuse the client's types, or a mistake in them would go unnoticed.
- Never guess. A fake answers 501 to requests it does not implement, and `labtest` fails the test.
- To add a service, implement `testlab.Service` and use it in a scenario. Another *arr app can embed `arr`, which has the shared endpoints.
- To add a scenario, add it to `Scenarios()`. Tests and `make lab:up` can both use it at once.
- Use only the standard library, so that every package can use the lab in its tests.
- Never add a field from memory. Tests compare the fakes with real apps, as described below.
- If a service is closed source, like Plex, try each request on a throwaway server first, as described below.

### Comparing with real apps

`encoding/json` ignores a field that an app does not send. If a client reads a wrong name, the value is just empty, and a fake with the same mistake hides it. Tests therefore compare our fakes and clients with recordings of real apps in `backend/internal/testlab/apishape/recorded/`:

- A fake may only send fields that the real app sends, in the same place and with the same type.
- A client may only read fields that the real app sends, with a type that fits.

A recording holds the app's version and the names and types of its fields. It has no values, such as titles, addresses, or keys. `make ci` needs no real app.

| App | Tested with |
|---|---|
| Radarr | 7.1.2 |
| Sonarr | 4.0.20 |
| Plex | 1.43.6 |

Other versions are not known to have problems. They are just not compared.

To record an app again, for example after an upgrade, read the address and key into the environment and run the command. It sends only GET requests:

```bash
read -r RECORD_URL && read -rs RECORD_KEY && export RECORD_URL RECORD_KEY
make lab:record APP=radarr
```

- Record an app with a varied library. A field that none of its items has is missing from the recording.
- Look at the changes before you commit them, and update the table above.
- When a client sends a new GET request, add it to `apishape/apps.go`, and its type to `backend/internal/integrations/recorded_test.go`.
- If a difference is intended or cannot be fixed yet, add it to the known differences in the test, with the reason. The test fails when the difference is gone, so the list stays correct.

### Trying requests on a real Plex

The recordings only cover GET requests. To see what a change does, use a throwaway server with dummy files. It has no network, so it cannot reach your real server, your LAN, or the internet:

```bash
docker run -d --name plex-probe --network none -v "$PWD/media:/data" plexinc/pms-docker:1.43.6.11212-fa660d0cd
docker exec plex-probe curl -sg -H 'Accept: application/json' http://127.0.0.1:32400/library/sections
docker rm -f -v plex-probe
```

Create its libraries with the agent `tv.plex.agents.none`, which needs no internet. The first request for a new item can take over 20 seconds, because Plex tries to download a video decoder. The fake follows these results:

- **Labels:** `PUT /library/metadata/{id}` replaces all labels of an item, even if the request only adds or removes one. `PUT /library/sections/{id}/all?type=1&id={id}` keeps the others. Without an `id`, it changes the whole library, and an unknown `id` is not an error. To remove a label with a comma, encode its name twice.
- **Collections:** the library list shows at most two collections of an item, and never smart ones. After a collection is renamed, it still shows the old name. `GET /library/sections/{id}/collections` has all of them with their current names and marks smart ones with `smart="1"`. `GET /library/collections/{id}/children` has all items of one.
- **Posters:** an upload selects the picture and locks the field `thumb`. An empty `thumb` leaves the item without a poster. `PUT /library/metadata/{id}/thumb?url=default://` goes back to the one that Plex found.

## Scale and failure visibility

- SQLite uses one connection (`SetMaxOpenConns(1)`). Do not raise this; it avoids `database is locked`.
- SQLite allows only 1,000 levels in an expression. A query with one `OR` for each item fails with more items than that, so split it, as `BulkUpsertPending` does. A long `IN` list is fine.
- Silent skip is forbidden. A full deletion queue, a truncated preview, or a failed fetch must be visible to the caller or UI.
- `GET /preview` may return a capped page with `truncated` and `totalItems`. The UI must not present that slice as the whole library.
- Every outgoing request needs a time limit, because no other engine run can start before the current one ends. `http.DefaultClient` has none, so do not use it. Only file deletions have no fixed limit, because an app answers them when the files are gone. They end if the app makes no progress.

## Frontend composition

1. Pages orchestrate. They do not contain icon/color/label switches or ECharts option builders.
2. Shared domain maps live in `utils/` (see `diskGroupMode.ts`). New mode or event-type maps go there, not into a page. A new backend event type belongs in `ACTIVITY_FEED_EVENT_TYPES`, or in `BACKGROUND_EVENT_TYPES` if it only tells pages to refresh. A test fails if it is in neither.
3. Feature cards are presentational. They consume composables; they do not register app-lifetime SSE.
4. Fetch errors go through the error policy below. `console.warn` alone is not an error strategy.
5. REST calls go through `useApi()` (`GET` / `POST` / `PUT` / `PATCH` / `DELETE` over generated OpenAPI paths). Login, migration, connection health, and EventSource stay on raw ofetch. Do not cast REST responses with `as` — fix the spec instead. SSE payloads may still be cast.
6. Titles are only for display. Group and select media by `integrationId` and `externalId`, or by the ID of a queue entry, because different media can have the same title. The external ID of a season starts with the ID of its show (`12-s1`).

## Frontend error policy

| Category | Treatment | Examples |
|---|---|---|
| **Initial page load** | Inline error + retry. Keep last-good data if any. Never show the empty-state component. | Dashboard disk groups, preview, rules list, approval queue first fetch |
| **User-initiated action** | Error toast (`$t(...)`). | Run now, approve, save weights, manual delete |
| **Background refresh** | Stay silent unless consecutive failures. Do not fight `ConnectionBanner`. | SSE-triggered refetches, integration refresh |
| **Parse / display** | Inline fallback + `console.warn`. | Score-detail JSON parse |
| **Background polling** | Silent. Comment the site. | Connection health poll, automatic version check |

Do not invent a “3 failures then toast” counter without a shared helper. Prefer `useFetchStatus` with `ok | loading | error` and last-good data.
