## [4.2.3] - 2027-01-02

<sub>*"Oh, God, oh, God, we're all gonna die?" — Wash*</sub>

This release fixes a bug that made watched shows look unwatched if Plex is your only source of plays. If you use Plex without Tautulli or Tracearr, check your rules for plays before you upgrade, because they can now change what is deleted. Cleanup runs as soon as Capacitarr starts.

### Plays of Shows in Plex

Capacitarr did not count any plays of episodes in Plex, so every show looked as if nobody had ever watched it. Watched shows ranked too high for deletion, and an "always keep" rule for recently watched media did not protect them. All versions since v3.2.2 are affected. Movies are not, and neither are shows with plays in Tautulli or Tracearr. To see whether shows were deleted, open the History tab in the Library.

Shows now have their plays. Watched shows move down the list, so the next run can select other shows or movies instead.

Some "always keep" rules protect less than before. With "Last Watched" set to "never", "Play Count" set to 0, or "Watched by Requestor" set to "No", they kept every show. Now they only keep what they describe. Rules that favor deletion and use "Watched by Requestor" set to "Yes" did not match any show, and now they do.

To see the effect first, go to Settings, open Advanced, and turn off Enable Actual Deletions before you upgrade. Capacitarr then only simulates deletions.

### Upgrading From Earlier Versions

If you use Plex labels in your rules and upgrade from v4.2.1 or earlier, also read the [notes for v4.2.2](https://github.com/Ghent/capacitarr/releases/tag/v4.2.2). From v4.1.0 or earlier, read the [notes for v4.2.0](https://github.com/Ghent/capacitarr/releases/tag/v4.2.0) first. That release changes the database and can also pause cleanup for other reasons. Upgrading from v4.2.0 or later does not change the database.

## Highlights in v4.2.3

### Watched Shows in the Library

The "Dead" filter in the Library no longer lists shows that people have watched in Plex, and the score details show how often and when a show was played.

## What's Changed in v4.2.3

### 🐛 Bug Fixes

- *(plex)* Count the plays of episodes for their show ([c03c2f9](https://github.com/Ghent/capacitarr/commit/c03c2f9a0c42f8e5b7a2e37acd8fee47d322f4ef)) ([#265](https://github.com/Ghent/capacitarr/issues/265))

## [4.2.2] - 2027-01-01

<sub>*"Can't stop the signal, Mal. Everything goes somewhere, and I go everywhere." — Mr. Universe*</sub>

This release fixes rules for Plex labels, which never worked. If you use Plex and have a rule with "Media Server Label" or "Has Label", check it before you upgrade, because it can now change what is deleted. Cleanup runs as soon as Capacitarr starts.

### Rules for Plex Labels

Capacitarr did not recognize any labels in Plex, so every item looked as if it had none. An "always keep" rule for a label protected nothing, and media could be deleted in spite of it. Earlier versions are also affected. Tags in Jellyfin and Emby are not.

These rules now work, including those that favor deletion. Media with such a label can be deleted sooner than before.

Some "always keep" rules protect less than before. With "is not" or "does not contain", or with "Has Label" set to "No", they kept everything in Plex. Now they only keep what they describe, so media that has the label is no longer protected by them.

To see the effect first, go to Settings, open Advanced, and turn off Enable Actual Deletions before you upgrade. Capacitarr then only simulates deletions. See [Media Server Labels](https://github.com/Ghent/capacitarr/blob/main/docs/guides/scoring.md#media-server-labels).

### "Has Label" Is Deprecated

"Has Label" matches any label, even the ones that Capacitarr adds in sunset mode. These now count in Plex too, so an "always keep" rule with this field can keep everything in the sunset queue.

Existing rules keep working, but the field will be removed in a future version and is no longer offered for new rules. The Rules page shows a warning next to rules that use it. Edit them, choose "Media Server Label" instead, and enter the name of your label.

### Upgrading From v4.1.0 or Earlier

Read the [notes for v4.2.0](https://github.com/Ghent/capacitarr/releases/tag/v4.2.0) first. That release changes the database and can also pause cleanup for other reasons. Upgrading from v4.2.0 or v4.2.1 does not change the database.

## Highlights in v4.2.2

### Labels From Plex in the Rule Editor

When you create a rule for "Media Server Label", the editor now suggests the labels that exist in Plex.

### Shows With the Same Title in the History

The History tab in the Library now lists shows with the same title separately and names their app. Entries from before the upgrade are still grouped by title.

## What's Changed in v4.2.2

### 🐛 Bug Fixes

- *(plex)* Recognize labels in rules ([27dea57](https://github.com/Ghent/capacitarr/commit/27dea57e347a54e315b85930dde3efbaa5b5f8b1))
- *(rules)* Deprecate "Has Label" ([509b047](https://github.com/Ghent/capacitarr/commit/509b047626cd28011d03cd992d02af08428ec66c)) ([#254](https://github.com/Ghent/capacitarr/issues/254))
- *(audit)* Keep shows with the same title apart ([1cfe268](https://github.com/Ghent/capacitarr/commit/1cfe268caecfc59fde5f158bc3e4355a00a2cce0)) ([#223](https://github.com/Ghent/capacitarr/issues/223))

## [4.2.1] - 2027-01-01

<sub>*"No power in the 'verse can stop me." — River*</sub>

This release fixes a bug that could delete media from the wrong disk. You are affected if several apps use the same path and one of them reports no disk size.

### Apps That Report No Disk Size

If apps use the same path, such as `/media`, Capacitarr compares their disk sizes and free space to find out whether they may be on different disks. An app that reported no size was treated as sharing the disk of the others. When that disk was full, media of this app could be deleted too, even if it was on a different disk. Earlier versions are also affected.

Cleanup of such a disk is now paused until you choose. After the first run, go to Rules and look for a warning under Disk Thresholds. If there is one, click Choose disks. If the apps use different disks, give each disk its own number. Those disks then go to dry-run mode, so check their thresholds and set the mode again. If the apps share one disk, give them all the same number.

To see what an app reports, open System, then Status in that app, and look at Disk Space. See [Apps With the Same Mount Path](https://github.com/Ghent/capacitarr/blob/main/docs/getting-started/configuration.md#apps-with-the-same-mount-path).

### Upgrading From v4.1.0 or Earlier

Read the [notes for v4.2.0](https://github.com/Ghent/capacitarr/releases/tag/v4.2.0) first. That release changes the database and can also pause cleanup for other reasons. Upgrading from v4.2.0 does not change the database.

## What's Changed in v4.2.1

### 🐛 Bug Fixes

- *(engine)* Pause cleanup when an app reports no disk size ([64611bd](https://github.com/Ghent/capacitarr/commit/64611bd1d1e2b7d485d09ff361e6c63f3b81b197)) ([#249](https://github.com/Ghent/capacitarr/issues/249))

## [4.2.0] - 2027-01-01

<sub>*"I swear by my pretty floral bonnet, I will end you." — Mal*</sub>

Capacitarr now pauses cleanup when it could otherwise delete too much or the wrong media. After the upgrade, check the disk cards on the Rules page. If cleanup of a disk is paused, its card says why. Your disks can fill up until you fix the cause.

### Before You Upgrade

This release changes the database. Capacitarr saves a copy in `/config/backups/` first. If it cannot, it does not start, and the log says why. The usual cause is a full disk.

To undo the upgrade, see [Going Back to the Previous Version](https://github.com/Ghent/capacitarr/blob/main/docs/getting-started/deployment.md#going-back-to-the-previous-version).

### Recycle Bins in Radarr, Sonarr, Lidarr, and Readarr

If an app has its recycle bin on, cleanup of every disk that the app uses is now paused. Files in a recycle bin still take up space, so the disk stayed full and every run deleted more media.

To let cleanup continue, empty the recycle bin folder and then turn the recycle bin off. Without a recycle bin, deleted files cannot be restored. The steps are in [Recycle Bins](https://github.com/Ghent/capacitarr/blob/main/docs/getting-started/configuration.md#recycle-bins).

### Apps That Use the Same Path

The known issue from v4.1.0 is fixed. You can now choose which disk each app uses, without changing any paths.

If apps at the same path report different sizes or free space, cleanup of that disk is paused until you choose. Go to Rules, find the path under Disk Thresholds, and click Choose disks. If the apps use different disks, give each disk its own number. Those disks then go to dry-run mode, so check their thresholds and set the mode again. If the apps share one disk, give them all the same number. Some pooled storage, such as ZFS, reports different numbers for one disk.

Capacitarr cannot detect different disks that have nearly the same size and free space. If you have such disks, click Change disks and choose them yourself. See [Apps With the Same Mount Path](https://github.com/Ghent/capacitarr/blob/main/docs/getting-started/configuration.md#apps-with-the-same-mount-path).

### Rules That Need Plex, Seerr, or Another Service

If an "always keep" rule uses data from a service that does not answer, cleanup of all disks is now paused until it does. Earlier versions went on without the data and could delete media that the rule protects. The same applies if collection deletion is on for a media server, and that server, Radarr, or Sonarr does not answer.

Go to Settings, open Integrations, and check that every integration works. Turn off those you no longer use. Plex can now show an error that earlier versions missed, because its sign-in is no longer valid. In that case, sign in again. See [When a Service Is Down](https://github.com/Ghent/capacitarr/blob/main/docs/guides/scoring.md#when-a-service-is-down).

### Shows and Seasons in Sonarr

Earlier versions could delete a whole show although Show-Level Only was off. Now only single seasons are deleted. If you want whole shows to be deleted, turn on Show-Level Only for that Sonarr integration.

Files that were already deleted are not restored. To see what was deleted, open the History tab in the Library.

### Known Issue: Collections From Radarr

Capacitarr does not recognize Radarr's collections. An "always keep" rule for one does not protect its movies, and collection deletion for Radarr has no effect. Earlier versions are also affected. Collections from your media server are not.

Until this is fixed, protect these movies with a rule for their title or tag instead. Also turn off collection deletion for Radarr. Otherwise, whole collections can be deleted once it works. Follow [#216](https://github.com/Ghent/capacitarr/issues/216) for progress.

## Highlights in v4.2.0

### Same Titles Are Kept Apart

Movies and shows with the same title are now kept apart on the approval and library pages. Approving one season, or picking one show in the Library, no longer affects the others.

### Cleanup Stops When There Is Enough Space

Sunset mode now counts the items that are already on the countdown before it adds more. Several runs in a row no longer delete more than the disk needs.

### More Reliable Approvals

Approval mode no longer comes up empty when a run selects about 1,000 items. If an approved deletion fails or is cancelled, the item returns to the queue.

### Full Watch History From Tracearr

Capacitarr now reads the whole history and counts plays for seasons. Before, media that people had watched could look unwatched and be deleted sooner.

### Clearer Notifications

The summary of a run now says how many items were sent for deletion or need your approval, and whether cleanup of a disk is paused. Messages also arrive if the address of a Discord or Apprise channel redirects.

### Plex Sign-In and Phones

"Sign in with Plex" works again. The dashboard, Rules, and Settings pages now fit on phone screens.

## What's Changed in v4.2.0

### 🚀 Features

- *(rules)* Choose which disk each app uses ([373c781](https://github.com/Ghent/capacitarr/commit/373c7813ce40bae58d4ecd5d0c33c5d1bfcb5d5e))
- *(engine)* Pause cleanup while an app has its recycle bin on ([1a3e56e](https://github.com/Ghent/capacitarr/commit/1a3e56ed6db75222fb9cebc67e70decf361af2a4))
- *(ui)* Warn when an app has its recycle bin on ([f72a70d](https://github.com/Ghent/capacitarr/commit/f72a70dca4c4d45953cfbd6a3a0c8a6f99e39951))
- *(dashboard)* Link each failing integration to its settings ([b19ce8d](https://github.com/Ghent/capacitarr/commit/b19ce8d4a2ca6a854f3d2bd07b76676e45925aec))

### 🐛 Bug Fixes

- *(engine)* Delete single seasons instead of the whole show ([f807155](https://github.com/Ghent/capacitarr/commit/f807155bb22fed21025bf4259aab368d9e2e31f1)) ([#174](https://github.com/Ghent/capacitarr/issues/174))
- *(deletion)* Queue items again after their deletion was cancelled ([02d2c30](https://github.com/Ghent/capacitarr/commit/02d2c3098665cbb6ecff4b5ac61592f2f9bea1f2)) ([#173](https://github.com/Ghent/capacitarr/issues/173))
- *(engine)* Pause cleanup when apps disagree about a disk ([9795a85](https://github.com/Ghent/capacitarr/commit/9795a854d6f7943ac42975e19318265e9c9e968b))
- *(engine)* Keep different disks with nested mount paths apart ([a5ceceb](https://github.com/Ghent/capacitarr/commit/a5ceceb964aff57466774f0e28ff30227a1a507d))
- *(engine)* Stop repeated runs from deleting too much ([01918d3](https://github.com/Ghent/capacitarr/commit/01918d3d18564c3b6b011c1ebd73aa486dcd9b22)) ([#177](https://github.com/Ghent/capacitarr/issues/177))
- *(deletion)* Keep items that a rule protects while they are queued ([5e5ea7d](https://github.com/Ghent/capacitarr/commit/5e5ea7dccb6f45cee68314c761a2e53205a47db7)) ([#181](https://github.com/Ghent/capacitarr/issues/181))
- *(engine)* Count Tracearr plays for seasons ([446a543](https://github.com/Ghent/capacitarr/commit/446a5433e1345e9f690d69dee4f9cf2d1062f93a))
- *(ui)* Keep all Settings tabs reachable on phones ([8cae098](https://github.com/Ghent/capacitarr/commit/8cae098ae8ca1162172b6fc026e849935abfd2c4)) ([#154](https://github.com/Ghent/capacitarr/issues/154))
- *(ui)* Make the dashboard and Rules page fit on phones ([b72cd15](https://github.com/Ghent/capacitarr/commit/b72cd15f5e60c84338d7bb6f365b1d09684e721c))
- *(engine)* Read the full Tracearr watch history ([4e1f7fe](https://github.com/Ghent/capacitarr/commit/4e1f7fe94001900ec203755692323e7bc2d05a19))
- *(engine)* Respect the settings of every disk that holds part of a collection ([081a491](https://github.com/Ghent/capacitarr/commit/081a49104b4c7bb5daa117cac1c0515d1a38a5d9))
- *(approval)* Return items to the queue when their deletion fails or is cancelled ([080ce1d](https://github.com/Ghent/capacitarr/commit/080ce1d4dfd9f620608cd9c02f85d66cbb2b2e60))
- *(ui)* Show all events in the live activity feed ([93d2748](https://github.com/Ghent/capacitarr/commit/93d2748db1a37f69bb65eca33e3b0b69e0693624))
- *(integrations)* Keep movies and shows with the same TMDb ID apart ([6fcdfd7](https://github.com/Ghent/capacitarr/commit/6fcdfd7cb126a0c816e73d8651d601e5c50331ee)) ([#192](https://github.com/Ghent/capacitarr/issues/192))
- *(seerr)* Ignore declined requests ([c1bc16f](https://github.com/Ghent/capacitarr/commit/c1bc16f5d9c4b7e8953c6e6a3453004e5788d859))
- *(engine)* Free enough space when items are skipped ([721a8f3](https://github.com/Ghent/capacitarr/commit/721a8f35a4e0ee522b5cff595716b9e298dc698a)) ([#193](https://github.com/Ghent/capacitarr/issues/193))
- *(frontend)* Remove the service worker of older versions ([96d19ea](https://github.com/Ghent/capacitarr/commit/96d19ea3efbe246a697403b3402755ae9c59286e))
- *(plex)* Make "Sign in with Plex" work again ([808c833](https://github.com/Ghent/capacitarr/commit/808c8331bed8bda2ee6b7108ecab4ad4090b1220))
- *(plex)* Fail the connection test if the token is rejected ([89f8b71](https://github.com/Ghent/capacitarr/commit/89f8b710707815f7a5714c58f824e519ac88053d))
- *(engine)* Keep protected media while a service is down ([5b9fd43](https://github.com/Ghent/capacitarr/commit/5b9fd437425e4b9f77eb8609981a3bcfeead3a05)) ([#200](https://github.com/Ghent/capacitarr/issues/200))
- *(integrations)* Delete media when an app's URL redirects ([6df9998](https://github.com/Ghent/capacitarr/commit/6df9998f2586bdcebc637c19e63edf2515f1c636)) ([#202](https://github.com/Ghent/capacitarr/issues/202))
- *(sonarr)* Keep new seasons when their files cannot be read ([25e131a](https://github.com/Ghent/capacitarr/commit/25e131a472f0ef08f4b4ef30dba1c068b0e14271)) ([#201](https://github.com/Ghent/capacitarr/issues/201))
- *(deletion)* Follow the disk's mode after a failed link update ([a8e032f](https://github.com/Ghent/capacitarr/commit/a8e032f73d4d7b67210b6477f254ffd417e7933c)) ([#205](https://github.com/Ghent/capacitarr/issues/205))
- *(engine)* Delete collections only from servers that have it turned on ([a02e3ae](https://github.com/Ghent/capacitarr/commit/a02e3aef5ca3dcbcfe421a181c142bd7108fdee0)) ([#209](https://github.com/Ghent/capacitarr/issues/209))
- *(sunset)* Stop deleting more than the disk needs ([05cf563](https://github.com/Ghent/capacitarr/commit/05cf563ae8253304df7550a91e17c52847717276)) ([#198](https://github.com/Ghent/capacitarr/issues/198)) ([#199](https://github.com/Ghent/capacitarr/issues/199))
- *(sunset)* Keep runs going when a poster server does not answer ([8f5c438](https://github.com/Ghent/capacitarr/commit/8f5c438f696001586a348325148279159ae228d0)) ([#207](https://github.com/Ghent/capacitarr/issues/207))
- *(approval)* Offer every item when a run selects about 1,000 ([4e49378](https://github.com/Ghent/capacitarr/commit/4e493782c51cab93252f7a73facb39d0d34e9a85)) ([#203](https://github.com/Ghent/capacitarr/issues/203))
- *(notifications)* Say what a run sent for deletion ([156ca17](https://github.com/Ghent/capacitarr/commit/156ca178a5ceca2689e8bcae7c3eed5176528e7a)) ([#197](https://github.com/Ghent/capacitarr/issues/197))
- *(notifications)* Say when the cleanup of a disk is paused ([38401de](https://github.com/Ghent/capacitarr/commit/38401de2abb59c54367918966b89a06118af9ea4)) ([#220](https://github.com/Ghent/capacitarr/issues/220))
- *(approval)* Approve only what you selected ([4d9f39e](https://github.com/Ghent/capacitarr/commit/4d9f39e69bcc550758664323a7ca89a4d1d9a6c7)) ([#218](https://github.com/Ghent/capacitarr/issues/218))
- *(library)* Select only the show you picked for deletion ([83ff132](https://github.com/Ghent/capacitarr/commit/83ff132788ac219915c3bb92e39748b38efa01e2)) ([#222](https://github.com/Ghent/capacitarr/issues/222))
- *(help)* Correct what it says about collections, apps, and the audit log ([e411bb8](https://github.com/Ghent/capacitarr/commit/e411bb8b9bb05a9735fefa120d7ae1a72dc430eb))
- *(notifications)* Correct the Apprise address in the settings and docs ([4a91cd9](https://github.com/Ghent/capacitarr/commit/4a91cd96f1d20c10f1780d9cc558bfde7b2ba739))
- *(notifications)* Send every summary when only some disks are in dry-run mode ([d6738b5](https://github.com/Ghent/capacitarr/commit/d6738b563f10797670bda7af8ca831ad5d653a24)) ([#219](https://github.com/Ghent/capacitarr/issues/219))
- *(notifications)* Deliver messages when a channel's URL redirects ([f60393c](https://github.com/Ghent/capacitarr/commit/f60393c9f528a362557dc55f44ded5a03b425ece)) ([#225](https://github.com/Ghent/capacitarr/issues/225))

## [4.1.0] - 2026-12-30

## ⚠️ Upgrade Notes for v4.1.0

### 💾 Before you upgrade

This release changes the database. Capacitarr now saves a copy in `/config/backups/` first. If it cannot, it does not start, and the log says why. The usual cause is a full disk.

To undo the upgrade, see [Going Back to the Previous Version](https://github.com/Ghent/capacitarr/blob/main/docs/getting-started/deployment.md#going-back-to-the-previous-version).

### 💽 If your apps use the same path for different disks

**Known issue:** Capacitarr can delete media from the wrong disk if two apps, such as Radarr and Sonarr, use the same container path for different disks. For example, both use `/media`, but movies and shows are on separate drives.

Capacitarr treats them as one disk. When one drive fills up, it can delete media from the other, which frees no space where it is needed. Earlier versions are also affected.

You are not affected if your apps share the same disk, or if each disk has its own path.

Until this is fixed:

1. Set the disk group to dry-run mode, and clear any deletions that are already waiting.
2. Give each app its own container path, such as `/movies` and `/tv`, and update its root folders and existing media to match.
3. Set the mode and thresholds of the new disk groups. They do not copy the old group's settings, and start in dry-run mode unless you changed `defaultDiskGroupMode` through the API.

Follow [#147](https://github.com/Ghent/capacitarr/issues/147) for progress.

### 📺 If Capacitarr deleted single seasons from Sonarr

In earlier versions, deleting one season deleted the files of every season of that show. This is fixed, but deleted files are not restored. Check in Sonarr for shows that are missing other seasons.

### 🌅 If you use sunset mode

Items whose deletion failed or was cancelled could get stuck in the sunset queue. The upgrade gives them a new countdown, after which they are deleted. Check the queue and cancel anything you want to keep.

## ✨ Highlights in v4.1.0

- **Safer deletions:** deleting one Sonarr season no longer deletes the others, and actions on one item no longer affect another with the same title.
- **Disk groups:** folders with similar names, such as `/media/tv` and `/media/tv2`, and disks mounted inside another are no longer mixed up.
- **Sunset mode:** cancelling or rescheduling an item now also stops a deletion that is already queued. Failed deletions are tried again.
- **Approval mode:** snoozed items stay snoozed when disk usage drops below the threshold.
- **Safer upgrades and errors:** the database is copied before each upgrade that changes it. If Capacitarr cannot read data that a deletion depends on, it does not delete.
- **Bug reports:** **Settings → Diagnostics** creates a report that you can paste into an issue. Check it before you post it, because it includes folder paths and local addresses.

## What's Changed in v4.1.0

### 🚀 Features

- *(deletion)* Identify queued items by ID instead of title ([c3a5a60](https://github.com/Ghent/capacitarr/commit/c3a5a60913c4257c64b81d01b70308d436bd34ee))
- *(settings)* Add a copyable diagnostics report ([e6c8f7f](https://github.com/Ghent/capacitarr/commit/e6c8f7fe9f43aafcade2f18b8bb13585c9e5926d)) ([#148](https://github.com/Ghent/capacitarr/issues/148))
- *(db)* Back up the database before running migrations ([a0a92ed](https://github.com/Ghent/capacitarr/commit/a0a92edc5cdf03444b023c6c22929da084b2bb1c)) ([#159](https://github.com/Ghent/capacitarr/issues/159))

### 🐛 Bug Fixes

- *(engine)* Evaluate each item on its own disk group only ([51104d7](https://github.com/Ghent/capacitarr/commit/51104d73c368790e76b300dd738edd1ae2cbdc1c))
- *(deps)* Update node-forge to 1.5.0 ([6296f5b](https://github.com/Ghent/capacitarr/commit/6296f5b154ce60d8126101735ecb1b52a0b396da))
- *(approval)* Refuse holds whose disk group is gone ([c680d9d](https://github.com/Ghent/capacitarr/commit/c680d9d9a5c439f1336404e817f52e25f4ca6e8d))
- *(deletion)* Resolve a manual delete's disk group from the item's path ([5c87023](https://github.com/Ghent/capacitarr/commit/5c87023eae5ee564fedf02e838041334a2aa882e))
- *(approval)* Keep active snoozes when usage drops below the threshold ([f6c9f82](https://github.com/Ghent/capacitarr/commit/f6c9f82acfe47bfc3a34d74ef19d488b5aa19fe1))
- *(rules)* Show when the live preview is truncated or failed to load ([8fbc59c](https://github.com/Ghent/capacitarr/commit/8fbc59c645961fd77473ede08344597c17b7463d))
- *(sonarr)* Delete only the selected season's files ([91a26a8](https://github.com/Ghent/capacitarr/commit/91a26a8577c2961aeab4a813c87795250d9df17e))
- *(sonarr)* Stop requesting all episode files at once ([66fd997](https://github.com/Ghent/capacitarr/commit/66fd997574293bfded0804e927f01b9cff888614)) ([#131](https://github.com/Ghent/capacitarr/issues/131)) — reported by @Bruxes
- *(sunset)* Retry or remove items whose deletion did not happen ([076a112](https://github.com/Ghent/capacitarr/commit/076a112909819af6aee3cd1830314dfa06f15166)) ([#123](https://github.com/Ghent/capacitarr/issues/123))
- *(sunset)* Stop the queued deletion when an item is rescheduled ([4bb71ff](https://github.com/Ghent/capacitarr/commit/4bb71ffec52857c23965d7403fe7e1d22e29035f)) ([#149](https://github.com/Ghent/capacitarr/issues/149))
- *(settings)* Make the API key Copy button work over plain HTTP ([6608bcb](https://github.com/Ghent/capacitarr/commit/6608bcb80c148d20f2da3b78ed99c238bf850e8a)) ([#155](https://github.com/Ghent/capacitarr/issues/155))
- *(db)* Move the startup schema fixups into a migration ([9802837](https://github.com/Ghent/capacitarr/commit/980283754215a79fae813120278fbb21d831f6cd)) ([#91](https://github.com/Ghent/capacitarr/issues/91)) ([#150](https://github.com/Ghent/capacitarr/issues/150))
- *(backup)* Replace the day's backup instead of failing ([3d060fb](https://github.com/Ghent/capacitarr/commit/3d060fbc6ce11418e1c95afcf6e2f1aea4a02fb9)) ([#146](https://github.com/Ghent/capacitarr/issues/146))
- *(db)* Stop when a table is missing instead of recreating it ([93caa59](https://github.com/Ghent/capacitarr/commit/93caa596fc334ed70870f42351b3340ca83952c9)) ([#158](https://github.com/Ghent/capacitarr/issues/158))
- *(services)* Stop treating database errors as missing data ([f40a3bd](https://github.com/Ghent/capacitarr/commit/f40a3bd7215919194539921146cf13b83099830b)) ([#88](https://github.com/Ghent/capacitarr/issues/88))
- *(jobs)* Rescore sunset holds only when all inputs load ([41c2713](https://github.com/Ghent/capacitarr/commit/41c2713fd3055132a7999bed97638a4f6630a22f))
- *(ui)* Show toasts on screen instead of below the page ([f4a44d6](https://github.com/Ghent/capacitarr/commit/f4a44d66196bb0e90fc72945deeacd27988be3cc))
- *(backup)* Stop a sync import when settings are not backed up ([3d0b9f4](https://github.com/Ghent/capacitarr/commit/3d0b9f4bd8dd4a918558d3a07ddd25426703c6d8)) ([#164](https://github.com/Ghent/capacitarr/issues/164))
- *(approval)* Save an approval before queueing its deletion ([77f1f3c](https://github.com/Ghent/capacitarr/commit/77f1f3cc885b89a770c804e81620defb66481ee4)) ([#166](https://github.com/Ghent/capacitarr/issues/166))

## [4.0.0] - 2026-12-23

## ⚠️ Upgrade Notes for v4.0.0

### 💾 Before you upgrade

Back up your `/config` folder. This release changes the database.

If your Docker image tag is `:3`, change it to `:4` or `:stable`. Otherwise you will stay on version 3.

### 🔑 Signing in

Everyone has to sign in again once after the upgrade. You can now choose how long you stay signed in under **Settings → Security**.

You can also sign in with OIDC. This is experimental and has only been tested with Dex. See the [setup guide](https://github.com/Ghent/capacitarr/blob/main/docs/getting-started/configuration.md#oidc-experimental).

### 🚪 If you use `AUTH_HEADER`

`AUTH_HEADER` is removed, because anyone who could reach Capacitarr directly could use it to sign in without a password. You now sign in with your Capacitarr username and password, even behind an authentication proxy.

If you never set a password, or forgot it, run this command after the upgrade. Replace `CONTAINER_NAME` with the name of your container, usually `capacitarr`:

```bash
docker exec -it CONTAINER_NAME capacitarr reset-password
```

Capacitarr now has one account. Extra accounts that the proxy created are deleted, along with their API keys. If an app stops connecting, generate a new key under **Settings → Security**.

For details, see [Upgrading from `AUTH_HEADER`](https://github.com/Ghent/capacitarr/blob/main/docs/getting-started/deployment.md#upgrading-from-auth_header).

### 📋 If you have shared your logs

Logs from earlier versions can contain Plex tokens, Tautulli keys, and webhook URLs. Replace any that may have been in logs you shared.

### 🩺 If you use a custom healthcheck

The image now has its own healthcheck, so you can remove yours. If you keep it and use `BASE_URL`, include that in the healthcheck path.

### 📱 If you installed Capacitarr as an app (PWA)

This is no longer supported. Open Capacitarr in your browser instead.

### 🐞 If you run in debug mode

Debug mode no longer uses a fixed JWT secret. Set `JWT_SECRET`, or you will be signed out at each restart.

## What's Changed in v4.0.0

### 🚀 Features

- Generate frontend API types from OpenAPI (#61) ([fc20df2](https://github.com/Ghent/capacitarr/commit/fc20df2d26115b67ae23dac205400a9af6e7756f))
- Bind four execution presets on one shared machine (#66) ([f39496e](https://github.com/Ghent/capacitarr/commit/f39496e3112ccc2fe09e10616615e686d82ba60f))
- *(scorecard)* Show engine input and raw-score conversion ([18e0885](https://github.com/Ghent/capacitarr/commit/18e0885da43e1effed9437db7a11ee3a76b815bb))
- *(frontend)* Type REST fetches through generated OpenAPI paths ([d81ebb0](https://github.com/Ghent/capacitarr/commit/d81ebb0f65469d60df889e97035606a40e95996e))
- *(auth)* [**breaking**] Use a single login with stored sessions ([11555ec](https://github.com/Ghent/capacitarr/commit/11555ecde54537c6e316ae63f46cc3999d0d05b7))
- *(auth)* Add optional OIDC sign-in ([35f616a](https://github.com/Ghent/capacitarr/commit/35f616ab86622c66595820003e00d8bfaf66f96e))

### 🐛 Bug Fixes

- *(deletion)* Stabilize cancel, snooze, and health/security quick wins ([d138eb5](https://github.com/Ghent/capacitarr/commit/d138eb560f11aff1bdfb3c3b24151c47ee3cd39b))
- *(deletion)* Add phase 2 audit intent, CAS handoffs, and proxy auth ([e48035d](https://github.com/Ghent/capacitarr/commit/e48035d8dc3ddff6e7878fc5cce6800fb38fdbed))
- *(ci)* Clear golangci-lint G706 and ESLint import/first failures ([8e34c8f](https://github.com/Ghent/capacitarr/commit/8e34c8f687d66ebcff2184045a95bc03bf722615))
- *(security)* Resolve govulncheck, SCA, and Semgrep CI failures ([f246b25](https://github.com/Ghent/capacitarr/commit/f246b257ae1903f1c21dadb5dcde76e8a82ac35a))
- *(deps)* Restore CI workflows and unblock the Docker image build ([1cf61f9](https://github.com/Ghent/capacitarr/commit/1cf61f945ba99ebac7a0d3164632650ddfd54d8d))
- *(jellyfin)* Send MediaBrowser Authorization for Jellyfin 12 ([311c32b](https://github.com/Ghent/capacitarr/commit/311c32bd6722271c6a8a0d1852cf41d67924c3b3)) — reported by @coolhand72 ([#42](https://github.com/Ghent/capacitarr/issues/42))
- *(health)* Track integrations enabled after startup ([a754382](https://github.com/Ghent/capacitarr/commit/a7543820a1b0cd7463c1d3b8b6c2fafdee7637a1)) — reported by @trevorswanson ([#41](https://github.com/Ghent/capacitarr/issues/41))
- *(release)* Mark SemVer pre-releases and serialize tag workflows ([77e2b98](https://github.com/Ghent/capacitarr/commit/77e2b981438cd70540a3c5b54f4b14e233b99300))
- *(sonarr)* Fetch episode files in one request per poll (#51) ([cbbd949](https://github.com/Ghent/capacitarr/commit/cbbd949c05c45a6cd264121a292a7d2e7316e20b))
- Failed delete, import, and reset must not lie (#60) ([23649e2](https://github.com/Ghent/capacitarr/commit/23649e21cb3fdedb10145bda8cf56203a7489a3c))
- Deletion queue overflow and preview scale guards (#59) ([c0c159c](https://github.com/Ghent/capacitarr/commit/c0c159c5a288f1c78678d9afdae071484c3be0c9))
- Cancel sunset holds when leaving sunset mode ([2a2f09b](https://github.com/Ghent/capacitarr/commit/2a2f09b4078aaae44d57e6e262dc5f68a8114b4e))
- Honest sunset executor (IntegrationID, unclaim, batch size) ([324f693](https://github.com/Ghent/capacitarr/commit/324f693c857fb8f07947d156bab2cb611f1a1f63))
- Fold sunset into shared score-filter-expand pipeline ([b0a1d10](https://github.com/Ghent/capacitarr/commit/b0a1d1083cf8fc5204232562de5a2642378db3da))
- Mode-change exits and sunset hold protocol ([970a97b](https://github.com/Ghent/capacitarr/commit/970a97be5827cfd908f7b4e6b284fd666675ad56))
- Live-admit unheld candidates when sunset escalate cannot meet target ([c1014b6](https://github.com/Ghent/capacitarr/commit/c1014b6d8eb0a6b44f7842638b13782366e6947b))
- Posters on create, engine rescore, and DiskGroupPolicy bindings ([4708f29](https://github.com/Ghent/capacitarr/commit/4708f29f0e3ed8622f554d516427c445c6453a79))
- *(deps)* Patch remaining site CVEs after Dependabot #63 ([1d5dfab](https://github.com/Ghent/capacitarr/commit/1d5dfab758f17e1280507dd6a3b54ff3bb532bec))
- *(deps)* Resolve Go vulnerabilities reported by govulncheck ([5422427](https://github.com/Ghent/capacitarr/commit/5422427e694beb8e272bd033205722e1cc56fc55))
- *(deps)* Resolve frontend vulnerabilities ([6e26f54](https://github.com/Ghent/capacitarr/commit/6e26f54adcee082251da30f380b655ccefc37c1b))
- *(security)* Allow the Nuxt import map through CSP ([0dbad5a](https://github.com/Ghent/capacitarr/commit/0dbad5a509d08f254eeb1aad6d20599ab6f253be)) ([#78](https://github.com/Ghent/capacitarr/issues/78)) — reported by @LowkeyBiggy
- *(plex)* Decode on-deck Rating array and request GUIDs ([f867ac9](https://github.com/Ghent/capacitarr/commit/f867ac9df6f64a04e9d434a7806bd274b9188257))
- *(db)* Keep existing preferences when seeding defaults ([ef3e3e5](https://github.com/Ghent/capacitarr/commit/ef3e3e531191507db4771b9acafeabe037c8f995))
- *(deps)* Resolve remaining site audit findings ([01ee0ba](https://github.com/Ghent/capacitarr/commit/01ee0ba1a0cd8de88da44a66d22e5c4593e18e2a))
- *(integrations)* Record matching Test results on connection health ([3b7fca2](https://github.com/Ghent/capacitarr/commit/3b7fca20d936dbd69e07aad5e7e5c2be48bcd33e))
- *(docker)* Follow BASE_URL for healthchecks, cookies, and the icon ([313ae83](https://github.com/Ghent/capacitarr/commit/313ae839bbda368bc6141f255450a970edee1fcc)) ([#101](https://github.com/Ghent/capacitarr/issues/101))
- *(deletion)* Keep the worker running after a panic ([ebfaaa1](https://github.com/Ghent/capacitarr/commit/ebfaaa1e3e47a42299472c280117294472fb3244))
- *(auth)* Reject the proxy placeholder password at login ([d9132aa](https://github.com/Ghent/capacitarr/commit/d9132aaca292581fe6f60fbb0bc80966f5c5fed1))
- *(deletion)* Keep the grace period when shutting down ([847f4b2](https://github.com/Ghent/capacitarr/commit/847f4b269b82f182ac20630e7a4bdb6753eaf308))
- *(auth)* Reject stored hashes and empty values as API keys ([7c8363b](https://github.com/Ghent/capacitarr/commit/7c8363b0c22fc3e97fb5f36f79c7db33ae7259cf))
- *(auth)* End sessions when the password or username changes ([4b1b9c7](https://github.com/Ghent/capacitarr/commit/4b1b9c7f81659e12e9d294a13475eccf924f0de3))
- *(config)* Stop using a fixed JWT secret in debug mode ([ded133f](https://github.com/Ghent/capacitarr/commit/ded133f17dc1c32881072086bbe8d83c85f29384))
- *(integrations)* Keep API keys out of logs and errors ([c1cb2e5](https://github.com/Ghent/capacitarr/commit/c1cb2e561b44193ef79e34160db9e3c325248b33))
- *(deletion)* Report manual deletes that could not be queued ([4295b33](https://github.com/Ghent/capacitarr/commit/4295b33ee70d13f608170d29c6f4aecf0e92c54a))
- *(api)* Return client errors for invalid input ([a01ff00](https://github.com/Ghent/capacitarr/commit/a01ff00d3de31eb1c1e1a6d4c0ae322a67900b8d))
- *(deletion)* Keep the pace when queued items are cancelled ([191197e](https://github.com/Ghent/capacitarr/commit/191197e17f4d55ed9e24819beeab87ce16016fa4))
- *(deletion)* Keep cancelled sunset items out of the queue after a restart ([b51104c](https://github.com/Ghent/capacitarr/commit/b51104c9b7acdf9ba14b543d62acab28f4180cfe))
- *(i18n)* Show English text when a translation is missing ([2573b3b](https://github.com/Ghent/capacitarr/commit/2573b3bdf2c21b962e156ba95aed089050372327)) ([#103](https://github.com/Ghent/capacitarr/issues/103))

## [3.4.0] - 2026-06-01

### 🚀 Features

- *(library)* Add tooltips to quick filter buttons ([d9b76cc](https://github.com/Ghent/capacitarr/commit/d9b76ccab43959f5047b1342af763b2447d23840))
- *(library)* Clarify selection breakdown for protected items ([4645ef3](https://github.com/Ghent/capacitarr/commit/4645ef38257ff4ef67b2cc4d9c2d564f05a7529b))

### 🐛 Bug Fixes

- *(library)* Show shield icon for protected items in grid select mode ([1dc6bb9](https://github.com/Ghent/capacitarr/commit/1dc6bb99ffbfc0c2911e5f3d25dce13b0317e0c7))
- *(dashboard)* Align mode badge and unify mode visuals across views ([2bab952](https://github.com/Ghent/capacitarr/commit/2bab952cb7fba8e20c9ef9808d8fd2253e46119a))
- *(library)* Use lock icon for protected selection slot ([7269117](https://github.com/Ghent/capacitarr/commit/7269117484c74190da2a9bf01df8a495e1b3fd4b))
## [3.3.6] - 2026-05-29

### 🐛 Bug Fixes

- *(poster)* Vertically center sunset overlay banner text ([14151ee](https://github.com/Ghent/capacitarr/commit/14151ee8aa77fce5b21173907d40aee3ac8729c6)) — reported by @Wesleyl89 ([#27](https://github.com/Ghent/capacitarr/issues/27))
- *(deps)* Override ws, postcss, brace-expansion in site to patch CVEs ([63f21f5](https://github.com/Ghent/capacitarr/commit/63f21f5329a752c714fa5fa860f732997596d948))
## [3.3.5] - 2026-05-29

### 🐛 Bug Fixes

- *(emby)* Request UserDataPlayCount/UserDataLastPlayedDate fields ([cb28970](https://github.com/Ghent/capacitarr/commit/cb2897098faf9571e7a805f29f4b98fc35e5efc3)) — reported by @Wesleyl89 ([#25](https://github.com/Ghent/capacitarr/issues/25))
## [3.3.4] - 2026-05-28

### 🐛 Bug Fixes

- *(deps)* Bump Go to 1.26.3 and patch x/image, x/net vulnerabilities ([b39ff3b](https://github.com/Ghent/capacitarr/commit/b39ff3bef894f1c3aa91768bf26f7efd289bd8e1))
- *(deps)* Bump nuxt to 4.4.6 and resolve all pnpm audit vulnerabilities ([b862516](https://github.com/Ghent/capacitarr/commit/b862516eb0179a4090bebfd4f0336a350451f03a))
- *(emby)* Base64-encode poster image data before upload ([4abab2e](https://github.com/Ghent/capacitarr/commit/4abab2edb4916cb8b0d6a09288d1a720bc5b6cdd)) — reported by @Wesleyl89 ([#24](https://github.com/Ghent/capacitarr/issues/24))
- *(approval)* Pass DiskGroupID through to DeleteJob in ExecuteApproval ([b54e5c3](https://github.com/Ghent/capacitarr/commit/b54e5c39c9af0f2b725b9f850b478cb6866050d3))
## [3.3.3] - 2026-05-28

### 🐛 Bug Fixes

- *(approval)* Resolve per-disk-group mode instead of global default ([b7c794b](https://github.com/Ghent/capacitarr/commit/b7c794b68b8c1df19e47fa35c0784c9c78d5a845))
## [3.3.2] - 2026-04-19

### 🐛 Bug Fixes

- *(emby)* Use dedicated TagService endpoints for label management ([fc8a46a](https://github.com/Ghent/capacitarr/commit/fc8a46a31851d19760ed831ffd06c955415dfd29))
## [3.3.1] - 2026-04-19

### 🐛 Bug Fixes

- *(sunset)* Use sunset threshold for byte budget calculation ([5a99db7](https://github.com/Ghent/capacitarr/commit/5a99db7349d57b3f4cf005137e5a6f0935c60313))
## [3.3.0] - 2026-04-17

### 🚀 Features

- *(integrations)* Add per-integration import exclusion setting ([43c653f](https://github.com/Ghent/capacitarr/commit/43c653f2fce5ab47e641aa079a29a1a41eccd2a8))
## [3.2.7] - 2026-04-16

### 🐛 Bug Fixes

- *(library)* Resolve Firefox table view rendering and scrollbar issues ([314a045](https://github.com/Ghent/capacitarr/commit/314a045868ddcb1bd1e1997cdc35fe8416ca1be3))
- *(library)* Use file-level dates for time-in-library accuracy ([603cee5](https://github.com/Ghent/capacitarr/commit/603cee5c218840c68c7845f0f2ce68bd1c0e97e8))
- *(ci)* Add --ignore-registry-errors to pnpm audit for npm 410 ([7c90917](https://github.com/Ghent/capacitarr/commit/7c909173031e99ca91f7093240af4b3498d85885))
## [3.2.6] - 2026-04-13

### 🐛 Bug Fixes

- *(dashboard)* Render both queued and deleted sparkline series for mixed per-disk-group modes ([2d301e5](https://github.com/Ghent/capacitarr/commit/2d301e59c7347bc0bc4cd746968df076d1904d83))
## [3.2.5] - 2026-04-13

### 🐛 Bug Fixes

- *(dashboard)* Derive mode indicators from per-disk-group modes ([daacd5b](https://github.com/Ghent/capacitarr/commit/daacd5b262de562264bc884416db8b97aedd6cdb)) — reported by @dimitarmanov ([#22](https://github.com/Ghent/capacitarr/issues/22))
## [3.2.4] - 2026-04-10

### 🐛 Bug Fixes

- *(lint)* Use MediaTypeEpisode constant to satisfy goconst ([dac2b1b](https://github.com/Ghent/capacitarr/commit/dac2b1b6896e7253c8651cd056f1a09c2f4fe156))
- *(ci)* Replace golangci-lint-action with Docker image to match Makefile ([5afd4a2](https://github.com/Ghent/capacitarr/commit/5afd4a2fe92bebd8a03128b48024ad787a14b089))
## [3.2.3] - 2026-04-10

### 🐛 Bug Fixes

- *(nav)* Add mobile navigation dropdown menu ([e0930e8](https://github.com/Ghent/capacitarr/commit/e0930e83c960c42f8a4b864b41a4ca52be3672ef)) — reported by @kiwi3007 ([#20](https://github.com/Ghent/capacitarr/issues/20))
- *(jellyfin)* Base64-encode poster image uploads ([ca117b1](https://github.com/Ghent/capacitarr/commit/ca117b10f6516381a8e0d28e423530c0f9943342)) — reported by @yannolerobot ([#21](https://github.com/Ghent/capacitarr/issues/21))
## [3.2.2] - 2026-04-10

### 🐛 Bug Fixes

- *(plex)* Use session history API for multi-user play counts ([25b84ac](https://github.com/Ghent/capacitarr/commit/25b84ac6263cedea1409c073b29dfc167d91bde0))
## [3.2.1] - 2026-04-07

### 🐛 Bug Fixes

- *(schema)* Prevent AutoMigrate from resetting disk group thresholds ([81586b0](https://github.com/Ghent/capacitarr/commit/81586b02b1fdcce4a4403b5ed9bd3839a560f096))
## [3.2.0] - 2026-04-06

### 🚀 Features

- *(diskgroup)* Add soft deletion with configurable grace period ([b3e1f19](https://github.com/Ghent/capacitarr/commit/b3e1f19250501838a72846d0888a7b99468ee247))

### 🐛 Bug Fixes

- *(deletion)* Centralise deletion ordering by score in DeletionService ([3a25d91](https://github.com/Ghent/capacitarr/commit/3a25d9194d875c21f2bcb481a2580f5743ac7478))
- *(diskgroup)* Seed sunset threshold default when switching to sunset mode ([efa9bf2](https://github.com/Ghent/capacitarr/commit/efa9bf2fd6f6e2c37ef3100b4f6da09dc7ad793f))
## [3.1.1] - 2026-04-06

### 🐛 Bug Fixes

- *(poller)* Preserve disk group thresholds when integrations are unreachable ([d1a1f37](https://github.com/Ghent/capacitarr/commit/d1a1f37b921a28c5b1454abdd4f6daf1b41a0bfb))
## [3.1.0] - 2026-04-06

### 🚀 Features

- *(sunset)* Add virtual show-level-only override for sunset mode ([78d321a](https://github.com/Ghent/capacitarr/commit/78d321a7d22014c4a3f0a6e89447e9ed5c9a8f85))
- *(help)* Add show-level evaluation help section and fix sunset details ([b78f343](https://github.com/Ghent/capacitarr/commit/b78f343a44966d1936bc0ec9326c37415020b9e5))
- *(ui)* Show integration instance names in disk group pill badges ([e21e7f0](https://github.com/Ghent/capacitarr/commit/e21e7f096c6440c5f44c209c9a7ed3c7b620d7b8))
- *(ci)* Add rolling :alpha and :beta Docker image tags for pre-release channels ([a1ff4c9](https://github.com/Ghent/capacitarr/commit/a1ff4c95700cfb0f58d91345fecbf4d72b7c2849))
- *(integrations)* Add automatic recovery with exponential backoff probing ([7c8e31f](https://github.com/Ghent/capacitarr/commit/7c8e31ff7dc06e8cf00e16c111136fd387684035))
- *(notifications)* Replace boolean toggles with tier-based notification levels ([217a05c](https://github.com/Ghent/capacitarr/commit/217a05cec34985b42f8a9289c62a2390d3a1a05e))
- *(sunset)* Add display style preference for overlay text ([69b51f8](https://github.com/Ghent/capacitarr/commit/69b51f8cec7ed7ebdb1e6abf9fbece7934f3828e))
- Add automatic database backup and startup schema validation ([3dce322](https://github.com/Ghent/capacitarr/commit/3dce3228ceb39bbf68cc2a661fe8b8d40baeccd1))

### 🐛 Bug Fixes

- *(ui)* Sunset mode UI polish and i18n fixes ([5b4b33e](https://github.com/Ghent/capacitarr/commit/5b4b33eea98fd42bfd19c3b735ec8e890e351687))
- *(ui)* Rearrange sunset settings card into logical groups ([7656a5b](https://github.com/Ghent/capacitarr/commit/7656a5b8f99b5fcfe94387b80ced4ba8d5ea332b))
- *(ui)* Replace browser confirm dialogs with UiDialog ([f0dff0b](https://github.com/Ghent/capacitarr/commit/f0dff0b588e33622014eb2a0fda70a054978bd6d))
- *(rules)* Show-level-only hides TV shows from deletion priority ([7534a67](https://github.com/Ghent/capacitarr/commit/7534a67a506ecfe9a9fe545735756a4600c4ebca))
- *(rules)* Restore score-based sort order in deletion priority view ([53d55ab](https://github.com/Ghent/capacitarr/commit/53d55ab3a23337364022711d9a81fe5cacf15923))
- *(deps)* Add pnpm overrides for site/ transitive dependency vulnerabilities ([d1d95e7](https://github.com/Ghent/capacitarr/commit/d1d95e7107040e5116a6d1f38ea875e274afec3e))
- *(integrations)* Handle Tautulli numeric rating_key fields ([2273684](https://github.com/Ghent/capacitarr/commit/227368405b6148477694bf292fbd492e2c7d9a82))
- *(integrations)* Preserve HTTP method across redirects in *arr API calls ([2cefd57](https://github.com/Ghent/capacitarr/commit/2cefd57c24f9aed76a5dac90d1d0385ca17d6e60))
- *(integrations)* Handle Tautulli fractional watched_status field ([01047ac](https://github.com/Ghent/capacitarr/commit/01047ac6dbc3ed3cbe6e52a27de98f7fb1b70dd3))
- *(integrations)* Add flexInt64 type for loose-typed API numeric fields ([87a90c8](https://github.com/Ghent/capacitarr/commit/87a90c8bca9f34e222652e69613cb435a31d3758))
- Comprehensive audit remediation and codebase cleanup ([d422322](https://github.com/Ghent/capacitarr/commit/d422322e1842d447920b329f2dce2e17b1a7c49f))
- *(audit)* Restore score display for deleted and cancelled history entries ([5dc3103](https://github.com/Ghent/capacitarr/commit/5dc31034a38b6d37b4470f8656a8d76d9c292e05))
- *(sunset)* Show 'Saved by popular demand' on poster cards ([b3f1576](https://github.com/Ghent/capacitarr/commit/b3f15762003663c76580ad7b4da2f1e76615643a))
## [2.3.2] - 2026-03-30

### 🚀 Features

- Add sunset mode with per-disk-group execution, media server labels, and poster overlays ([169af52](https://github.com/Ghent/capacitarr/commit/169af5224a1f9651dce65cf97dc60dbc4902b5e9))
- Multi-feature improvements — PATCH settings, sunset saved mode, poster overlays, and bug fixes ([f19fc81](https://github.com/Ghent/capacitarr/commit/f19fc814381baf8ce73518a01d13f90105f10b07))

### 🐛 Bug Fixes

- *(sunset)* Resolve queue persistence, label ID resolution, poster overlays, and settings race condition ([d641ab2](https://github.com/Ghent/capacitarr/commit/d641ab27d4f46f64a7ce4224a26944558a992e13))
- Clear all bypasses rate limiter and show-level preview displays correctly ([a880ba4](https://github.com/Ghent/capacitarr/commit/a880ba40cfdab8ddae10a459d66f9c6f30f72be7))
## [2.3.1-rc.2] - 2026-03-28

### 🐛 Bug Fixes

- *(dashboard)* Wrap VChart sparklines in explicit height containers ([20468ae](https://github.com/Ghent/capacitarr/commit/20468ae5e19d9e3a2fde8280a567f8062f43b175))
- *(announcements)* Correct GHCR registry URL typo ([e49682b](https://github.com/Ghent/capacitarr/commit/e49682b83d5c426e1eb993af4e5c9f4bd4ae800a))
## [2.3.1-rc.1] - 2026-03-28

### 🐛 Bug Fixes

- *(ci)* Use consistent DISCORD_WEBHOOK_URL env var name ([23aa85a](https://github.com/Ghent/capacitarr/commit/23aa85a8341258255e11c090354f0797a2596411))
- Resolve snooze queue, batch progress, sparkline, and approval queue bugs ([f451886](https://github.com/Ghent/capacitarr/commit/f451886c661317f3480812fb85b892b2cce54975))
## [2.3.0] - 2026-03-28

### 🚀 Features

- *(enrichment)* Add media server label enrichment ([2f5e911](https://github.com/Ghent/capacitarr/commit/2f5e911f6ed6d973f20b255ec5a36564d69f8888))
- *(ui)* Improve poster card readability and visual polish ([3127155](https://github.com/Ghent/capacitarr/commit/3127155c4b255be0d5649a117e19e5968fcbd911))
- *(ui)* Add announcement banner system and normalize localStorage keys ([e4b6edf](https://github.com/Ghent/capacitarr/commit/e4b6edf1f3c41f14cbef58f69dcd1b375735883e))

### 🐛 Bug Fixes

- *(deps)* Resolve node-forge and happy-dom security vulnerabilities ([d47680a](https://github.com/Ghent/capacitarr/commit/d47680aa754e2de812699b69673087f5ae85a263))
- *(events)* Use structured JSON marshal for SSE, regex-based CSP nonce, sync.Map factory ([8c887fe](https://github.com/Ghent/capacitarr/commit/8c887fe8e24681b03f39a785c0c6f42c3b1ab933))
- *(ci)* Prevent root-owned node_modules from Docker bind mounts ([5da7878](https://github.com/Ghent/capacitarr/commit/5da78785f403a41fcc87620936261f39727f894b))
- *(ci)* Pin Gitleaks version to v8.30.1 for Makefile parity ([a20900b](https://github.com/Ghent/capacitarr/commit/a20900b465350fa6d6e89c6941a07874c6b13c89))

### 🛡️ Security

- Remove Dependabot version updates ([743a93d](https://github.com/Ghent/capacitarr/commit/743a93d23a4f1292c3e0aeee546a80db1e54b8d2))
- *(deps)* Upgrade Node.js 22→24 and remove corepack ([c337fd8](https://github.com/Ghent/capacitarr/commit/c337fd870518fadfc69aaa6e90051f519e6db19f))
## [2.2.2-rc.1] - 2026-03-27

### 🚀 Features

- Migrate from GitLab to GitHub ([73ea246](https://github.com/Ghent/capacitarr/commit/73ea246a22e83c48a7f7dadc429b73079392b608))
- Migrate from GitLab to GitHub ([e390302](https://github.com/Ghent/capacitarr/commit/e39030251ed7e903b4ec8ff0be30cc3df3b6ecd4))

### 🐛 Bug Fixes

- *(lint)* Remove invalid golangci-lint v2 config fields ([dd107bc](https://github.com/Ghent/capacitarr/commit/dd107bca352160c3086165c843eaa1f804dd33ef))
- *(lint)* Add config verify to all golangci-lint Makefile targets ([eda7ea0](https://github.com/Ghent/capacitarr/commit/eda7ea062a7a605beb86b9b786ec5d4733a19f21))
- *(ci)* Use correct trivy-action version tag ([eac53db](https://github.com/Ghent/capacitarr/commit/eac53dbf27252cf0f9800c64878b95d45fad6bf7))
- *(site)* Handle pnpm install in Cloudflare build environment ([cf66833](https://github.com/Ghent/capacitarr/commit/cf668331c20762485bb90ca667e388f1ae359e85))
- *(site)* Fix pnpm detection in Cloudflare build ([6985449](https://github.com/Ghent/capacitarr/commit/69854497cd19c223cd60b058e96819fdc078ce23))
- *(site)* Use Cloudflare's built-in pnpm instead of corepack ([d69f42c](https://github.com/Ghent/capacitarr/commit/d69f42c65973a69c5a2d227da3d605021badfd87))
- *(site)* Self-install pnpm when not available in build env ([68cc05c](https://github.com/Ghent/capacitarr/commit/68cc05c9e1cb887fba49bf9fe41d05621a89ffc4))
- *(site)* Simplify build script — install pnpm unconditionally ([2eb7481](https://github.com/Ghent/capacitarr/commit/2eb74818bf2bbbb6d5c02ce001f79106d1502068))
- *(site)* Update remaining GitLab references and fix link rewriting ([7efefdf](https://github.com/Ghent/capacitarr/commit/7efefdfde0e7a8949f241e77868db316972ab9ec))
- *(site)* Correct Quick Start link path on landing page ([31dc9ae](https://github.com/Ghent/capacitarr/commit/31dc9ae00e84a8b811ed1ad05bfd24e267e33daa))
- *(site)* Use neutral color for GitHub icon in RepoStats ([b0b6b41](https://github.com/Ghent/capacitarr/commit/b0b6b41837ec4e91e96c219d3a3f0da525223445))
- *(ci)* Lowercase GHCR repository name in release workflow ([1d4217e](https://github.com/Ghent/capacitarr/commit/1d4217e4b3df9506465ba0266d2a90d3c31b1b77))
## [2.2.1] - 2026-03-26

### 🐛 Bug Fixes

- *(changelog)* Reclassify feat(docs) commits as docs in git-cliff ([3815406](https://github.com/Ghent/capacitarr/commit/38154068fff9b73c7b6acf21671e53ef2d9c5418))
- *(integrations)* Use correct v-model binding for modal switches ([2b14373](https://github.com/Ghent/capacitarr/commit/2b14373b56bd02d140c63a723b53d5b9fbc5bee3)) — reported by @tomislavf ([#8](https://github.com/Ghent/capacitarr/issues/8))
## [2.2.0] - 2026-03-26

### 🚀 Features

- *(collections)* Multi-source collection deletion with approval grouping ([7cae95f](https://github.com/Ghent/capacitarr/commit/7cae95feb9550a1df99707ea3d651f4392a84f4c))
- *(integrations)* Add Tracearr integration support ([a4a3e43](https://github.com/Ghent/capacitarr/commit/a4a3e43607305ea6a7e9b7f258ef2c3ba3c089cc)) — reported by @tomislavf ([#10](https://github.com/Ghent/capacitarr/issues/10))

### 🐛 Bug Fixes

- *(library)* Make Shows filter display seasons grouped by show ([4ad6cae](https://github.com/Ghent/capacitarr/commit/4ad6cae0638e2e60ba3f5167ae7297742e5c995c)) — reported by @tomislavf ([#9](https://github.com/Ghent/capacitarr/issues/9))
- *(library)* Improve shows/seasons UX across library management ([71a779c](https://github.com/Ghent/capacitarr/commit/71a779c60e0a11531191bb317efac749fdf6c7f0)) — reported by @tomislavf ([#9](https://github.com/Ghent/capacitarr/issues/9))
- *(ui)* Misc UI fixes — filters, selection, score colors, deletion priority ([9915978](https://github.com/Ghent/capacitarr/commit/99159786b98cbf4a5e41a91018e086bc0f90ab79)) — reported by @tomislavf ([#9](https://github.com/Ghent/capacitarr/issues/9))
- *(ui)* Resolve poster dimming in deletion priority grid view ([961a880](https://github.com/Ghent/capacitarr/commit/961a88013bf00efa9a858a1a16bf4ef7dc9c68d4)) — reported by @tomislavf ([#10](https://github.com/Ghent/capacitarr/issues/10))
- *(library)* Filter media type buttons by configured integrations ([169959a](https://github.com/Ghent/capacitarr/commit/169959af4a0dcd008171172bdc3a6602392b1422)) — reported by @tomislavf ([#9](https://github.com/Ghent/capacitarr/issues/9))
- *(engine)* Exclude scoring factors when integrations are broken ([e757024](https://github.com/Ghent/capacitarr/commit/e757024a61d3b8f8cbe729ed1fc376689a4f882e))
- *(engine)* Only count enricher errors toward capability failure ([ae71000](https://github.com/Ghent/capacitarr/commit/ae71000f39bdcf8bbee6e21edb6344a3e7c54b01))
- *(engine)* Remove Layer 2 from RequestPopularityFactor ([f7573c9](https://github.com/Ghent/capacitarr/commit/f7573c949790674f2b3de6ec49de5ae7cf6c839d))
- *(seerr)* Fix connection test and request count aggregation ([cb4b4c9](https://github.com/Ghent/capacitarr/commit/cb4b4c9726f31419f7e90d9568a3b732049ed4f5))
- *(integrations)* Add collection autocomplete for Jellyfin and Emby ([e626b75](https://github.com/Ghent/capacitarr/commit/e626b7589c96a2b41d73c3ed80ea3337e21292fd)) — reported by @tomislavf
- *(tracearr)* Use correct Public API endpoints verified from source ([b4bf49f](https://github.com/Ghent/capacitarr/commit/b4bf49f272907ec264d30bcbe288ae5b53a8f241)) — reported by @tomislavf

### 🛡️ Security

- Full codebase audit — security, docs, and code quality ([5701438](https://github.com/Ghent/capacitarr/commit/5701438a829b55d669fcb4881e4b1478a393adff))
## [2.1.0] - 2026-03-24

### 🚀 Features

- *(sonarr)* Add show-level-only evaluation toggle ([1949a90](https://github.com/Ghent/capacitarr/commit/1949a90b9a69917b9f307d5e5fafa42d2fa0c06c)) — reported by @tomislavf ([#8](https://github.com/Ghent/capacitarr/issues/8))

### 🐛 Bug Fixes

- *(deletion)* Clear queue on execution mode change ([bfa5a21](https://github.com/Ghent/capacitarr/commit/bfa5a2186a2efa304a847902b342d3b69eb98805))
- *(engine)* Exclude inapplicable scoring factors from evaluation ([420dfc9](https://github.com/Ghent/capacitarr/commit/420dfc98569dc40128b39e832ea95bd115889f57)) — reported by @tomislavf ([#6](https://github.com/Ghent/capacitarr/issues/6)) ([#7](https://github.com/Ghent/capacitarr/issues/7))
- *(jellystat)* Use x-api-token header instead of Authorization Bearer ([42d9731](https://github.com/Ghent/capacitarr/commit/42d9731deab4df67b9f06285ef1824aa0ebf6583)) — reported by @tomislavf ([#5](https://github.com/Ghent/capacitarr/issues/5))

### 🛡️ Security

- *(deps)* Pin all Docker images and eliminate curl-pipe-to-shell ([04ab628](https://github.com/Ghent/capacitarr/commit/04ab6287fbd1d4dd9ad4e8b31239133193dc52f0))
- Comprehensive codebase audit ([d07346f](https://github.com/Ghent/capacitarr/commit/d07346fac23468faf5edef55e8891d21ba3561e9))
## [2.0.0] - 2026-03-24

### 🚀 Features

- *(db)* [**breaking**] Replace 1.x incremental migrations with 2.0 baseline schema ([dbd9e3b](https://github.com/Ghent/capacitarr/commit/dbd9e3bc452cbd3b381dd11ed9329b10fc27ce40))
- *(integrations)* Define capability interfaces for 2.0 ([c4af106](https://github.com/Ghent/capacitarr/commit/c4af106bcd721dba0f2fd2135b3f6b95588a5a63))
- *(integrations)* Add IntegrationRegistry with capability-based discovery ([f78e2e5](https://github.com/Ghent/capacitarr/commit/f78e2e538e09d46e602363ed2e5755a7ef7e0b3c))
- *(services)* Add LibraryService with threshold resolution ([6f75afe](https://github.com/Ghent/capacitarr/commit/6f75afe5bd0b0649a8dc6e65c89c1fcf74a5d5a1))
- *(engine)* Add pluggable scoring factors with ScoringFactor interface ([93a5824](https://github.com/Ghent/capacitarr/commit/93a582434dcc63ec736320a61d8c988db3417850))
- *(integrations)* Add pluggable enrichment pipeline ([9ea631e](https://github.com/Ghent/capacitarr/commit/9ea631e597f4939396149c75c2cda068271fd210))
- *(engine)* Extract reusable Evaluator from poller ([1204bfc](https://github.com/Ghent/capacitarr/commit/1204bfc4d73048e2a45d6e56d502e58905e8bdc8))
- *(integrations)* Implement WatchlistProvider and RequestProvider on clients ([904b408](https://github.com/Ghent/capacitarr/commit/904b408a8008a8f599a5dc72c9355b65ab471087))
- *(services)* Add AnalyticsService and WatchAnalyticsService with API routes ([e328622](https://github.com/Ghent/capacitarr/commit/e3286225d63edc87121aee1aa98f7873a25d7c4d))
- *(routes)* Add Library CRUD API endpoints ([d2da99d](https://github.com/Ghent/capacitarr/commit/d2da99db359e35b2de9460d8663e17578e111a10))
- *(integrations)* Add plugin-style factory registration ([6bb490e](https://github.com/Ghent/capacitarr/commit/6bb490e13c6357711d3eeee045624de068dd8717))
- *(services)* Add BuildIntegrationRegistry using factory+capability pattern ([35bac22](https://github.com/Ghent/capacitarr/commit/35bac22dbf973ae315fb4f96b45f299c9962f9b0))
- *(rules)* Add rule impact preview with API endpoint ([83417a1](https://github.com/Ghent/capacitarr/commit/83417a154135ca4f695a32ef304d29ad2a11d3bb))
- *(frontend)* Replace ApexCharts with ECharts (Phase 3 start) ([8900e4e](https://github.com/Ghent/capacitarr/commit/8900e4ed22612e960400248825aacca8fa30efb1))
- *(frontend)* Add DashboardCard component for analytics pages ([f8e0b6e](https://github.com/Ghent/capacitarr/commit/f8e0b6e930d7af570802643667d591f6be6982ce))
- *(frontend)* Add Insights page with three-tab layout (Phase 4) ([dbed697](https://github.com/Ghent/capacitarr/commit/dbed697b5c660445094776cc4545732ba72257dc))
- *(frontend)* Add Insights nav link and i18n keys ([c64cff2](https://github.com/Ghent/capacitarr/commit/c64cff25b3331d62c8fa51a4282b9dfa31b1ca40))
- *(migration)* Add 1.x → 2.0 one-way data import (Phase 7) ([cee90b7](https://github.com/Ghent/capacitarr/commit/cee90b709fcf2ef57b9286668c7afeeda976567a))
- *(ui)* Add CreatableCombobox component with create-on-type ([5d802ce](https://github.com/Ghent/capacitarr/commit/5d802cee1b7847002151ac0a3130847da632a813))
- *(frontend)* Add virtual scrolling to dashboard activity feed ([da1fb43](https://github.com/Ghent/capacitarr/commit/da1fb433c36b660dfedf1fdf58276172935f7e81))
- *(events)* Add analytics_updated SSE event on preview cache refresh ([65123a5](https://github.com/Ghent/capacitarr/commit/65123a53cc178dc91a4a0f631827bc3bf97ef506))
- *(frontend)* Complete Phase 4 frontend restructuring ([615ad0f](https://github.com/Ghent/capacitarr/commit/615ad0fc38d79de6fc07d84ebc441675315e8958))
- *(frontend)* Wire Phase 6 frontend UI to backend APIs ([38cfa4b](https://github.com/Ghent/capacitarr/commit/38cfa4b05ad562229fefb00ba48b2c4378ed8fe0))
- *(migration)* Wire Phase 7 migration CLI, API, and frontend ([1c03b82](https://github.com/Ghent/capacitarr/commit/1c03b82e920228c612b748e703b042ecf5b5d9bc))
- *(dashboard)* Add score column, startup poll, deletion queue SSE, chart upgrades ([a603e76](https://github.com/Ghent/capacitarr/commit/a603e76f48b882671cf704ec6165a6335ab660a7))
- *(insights)* Redesign insights page with capacity-focused visualizations ([d7f3fe9](https://github.com/Ghent/capacitarr/commit/d7f3fe9378214515fe21a7fea7c010a40aa653e5))
- *(approval)* Add per-cycle queue reconciliation and threshold-triggered engine runs ([b52b43f](https://github.com/Ghent/capacitarr/commit/b52b43f25a451bcaa2936d376cfd5ed5efafab1b))
- *(deletion)* Add grace period, snooze, and clear queue (Phase 3) ([a2f6811](https://github.com/Ghent/capacitarr/commit/a2f68119913e57c19eca86ddcd51f8706a78951b))
- *(ui)* Always-visible deletion queue card with mode-specific empty states ([9ad5f89](https://github.com/Ghent/capacitarr/commit/9ad5f892c6a3822b49f4c9df8197e15ffb2ea728))
- *(deletion)* Return dry-deleted approval items to pending status ([dce5533](https://github.com/Ghent/capacitarr/commit/dce55335c61ccc883304bc6e04991fc148e5198d))
- *(rules)* Add combined rule context endpoint and extract field definitions ([6aaeef7](https://github.com/Ghent/capacitarr/commit/6aaeef73877fd3d85d0d70f0a303920c878a1014))
- *(rules)* Add edit custom rules UI with card state-swap pattern ([71aa48b](https://github.com/Ghent/capacitarr/commit/71aa48b34d3fc95f7089c280226bdfa0f920b66a))
- *(ui)* V-motion presets, virtual scrolling, disk group sparkline ([8e27ef6](https://github.com/Ghent/capacitarr/commit/8e27ef61129d61359596599d25e2ba5bdc77e5c1))
- *(ui)* Replace disk group bar+sparkline with gauge arc ([347f391](https://github.com/Ghent/capacitarr/commit/347f39121536a77b1edf81080c1e23e990bd3d83))
- *(ui)* Add target/threshold pointer markers on gauge arc ([417cca1](https://github.com/Ghent/capacitarr/commit/417cca1a3469eb3aa5cb5affad04d79f93ce9328))
- *(ui)* Gauge pulse fix, responsive disk group grid ([93f768e](https://github.com/Ghent/capacitarr/commit/93f768e4213bd8b0822b665edef3eb5591281b47))
- *(integrations)* Add Jellystat integration for Jellyfin analytics ([22efe4a](https://github.com/Ghent/capacitarr/commit/22efe4ad03ac9f987f90fc5c2f29a28852088c91))
- *(enrichment)* Add enrichment observability and match rate logging ([d02d236](https://github.com/Ghent/capacitarr/commit/d02d236b4fe133f6b844c8d1a2114efd0b4cf416))
- *(backup)* Rework import modes to merge/sync with per-item sync ([ef5791c](https://github.com/Ghent/capacitarr/commit/ef5791c10537b325b3b75ec95ba38ee130d5a76c))
- *(backup)* Add full-section import preview with field-level diffs ([9151009](https://github.com/Ghent/capacitarr/commit/9151009ea995fe744eac1491a792181452323418))
- *(backup)* Add stepper import flow with inline diff view ([9aa097a](https://github.com/Ghent/capacitarr/commit/9aa097a7cc035fdb19ccd3b3bc18a0dbf8f9f496))
- *(collections)* Add collection deletion data model and Radarr resolver ([7bf240a](https://github.com/Ghent/capacitarr/commit/7bf240abc271dcb3b6d462ff21d8d5c6390ca0f5))
- *(collections)* Add collection expansion in poller and deletion pipeline ([8e74e3a](https://github.com/Ghent/capacitarr/commit/8e74e3ab2b97c6ed6cccd93979b6d0a6b14ed642))
- *(collections)* Add collection enrichment from Plex, Jellyfin, and Emby ([41472e6](https://github.com/Ghent/capacitarr/commit/41472e628193a361f6b1c9fbfd2c66d1e12d9b80))
- *(collections)* Add collection indicators to frontend components ([3dce7f3](https://github.com/Ghent/capacitarr/commit/3dce7f3cdb2741e3fa1eac88ed2b7630a3280c63))
- *(collections)* Add integration settings toggle for collection deletion ([ebd129d](https://github.com/Ghent/capacitarr/commit/ebd129d8c1b881095591905ab98e1803df90c3bd))
- *(collections)* Add collection context to notification digest ([d59230a](https://github.com/Ghent/capacitarr/commit/d59230a27da0968427906f40fbabf48a866687ca))
- *(migration)* Trigger engine run after 1.x → 2.0 migration ([b6e7be3](https://github.com/Ghent/capacitarr/commit/b6e7be358d8a20d729174459e0f88ca966d31333))
- *(dashboard)* Reorder queue cards — deletion first ([c83ce18](https://github.com/Ghent/capacitarr/commit/c83ce187ddafbd24ceaab1b590ea96dfd7bd153c))
- Mode-aware sparkline with ghost series, evaluated band, pulse ([4e173d0](https://github.com/Ghent/capacitarr/commit/4e173d04dc5a9c20d18d57406338ff17a01587b7))
- *(sonarr)* Add show-level-only evaluation toggle ([e2e138c](https://github.com/Ghent/capacitarr/commit/e2e138c3a680b141b6fc677248f246580dc0aac0)) — reported by @tomislavf ([#8](https://github.com/Ghent/capacitarr/issues/8))
- *(collections)* Multi-source collection deletion with approval grouping ([7dbbbfc](https://github.com/Ghent/capacitarr/commit/7dbbbfc144e4cdbb38ac195540ba3e318a765fc7))
- *(integrations)* Add Tracearr integration support ([13088bc](https://github.com/Ghent/capacitarr/commit/13088bcdf4d79709b85569adcb1536fd179c1226)) — reported by @tomislavf ([#10](https://github.com/Ghent/capacitarr/issues/10))
- Migrate from GitLab to GitHub ([0e11ecb](https://github.com/Ghent/capacitarr/commit/0e11ecb70a4dead7019f349204e09e6736e197d6))
- Migrate from GitLab to GitHub ([9fc924b](https://github.com/Ghent/capacitarr/commit/9fc924be7f817854e834c30f0b3ca3e1893c5a4a))
- *(ui)* Add CreatableCombobox component with create-on-type ([1b78b18](https://github.com/Ghent/capacitarr/commit/1b78b187b21e2b4d554666b1e0cc0148e3cf1d13))
- *(frontend)* Add virtual scrolling to dashboard activity feed ([c169605](https://github.com/Ghent/capacitarr/commit/c169605108633b6d21eb2593a8bc1b1f49714fcf))
- *(events)* Add analytics_updated SSE event on preview cache refresh ([a2dd0cf](https://github.com/Ghent/capacitarr/commit/a2dd0cfb6e98b742f8e0b2efc7ff1c76027937d7))
- *(frontend)* Complete Phase 4 frontend restructuring ([7decba0](https://github.com/Ghent/capacitarr/commit/7decba08222292455f180404710ea1c518d74f5a))
- *(frontend)* Wire Phase 6 frontend UI to backend APIs ([db534e1](https://github.com/Ghent/capacitarr/commit/db534e156ba4790a898748a867bdf11da5b17da1))
- *(migration)* Wire Phase 7 migration CLI, API, and frontend ([234c6b4](https://github.com/Ghent/capacitarr/commit/234c6b427989e9fc8aaf09ded94d4502d5375d4b))
- *(dashboard)* Add score column, startup poll, deletion queue SSE, chart upgrades ([c7bbda2](https://github.com/Ghent/capacitarr/commit/c7bbda2e5f4dc60cffb24408e945bb805cc0f373))
- *(insights)* Redesign insights page with capacity-focused visualizations ([05c25b8](https://github.com/Ghent/capacitarr/commit/05c25b8fc1cdc7834eea8f49ce899f24c68e9f90))
- *(approval)* Add per-cycle queue reconciliation and threshold-triggered engine runs ([35617bc](https://github.com/Ghent/capacitarr/commit/35617bc648e46a8efb60313eb27ecb1abf4b04ad))
- *(deletion)* Add grace period, snooze, and clear queue (Phase 3) ([6822971](https://github.com/Ghent/capacitarr/commit/682297115e0f8b174349ca05265f7e21ba1ef313))
- *(ui)* Always-visible deletion queue card with mode-specific empty states ([0ce2e72](https://github.com/Ghent/capacitarr/commit/0ce2e72cc1571fe3362037f79604cdc2323fd09e))
- *(deletion)* Return dry-deleted approval items to pending status ([771ee12](https://github.com/Ghent/capacitarr/commit/771ee12d6e6bf21a164a479312fe0aed40d7f5e8))
- *(rules)* Add combined rule context endpoint and extract field definitions ([5504677](https://github.com/Ghent/capacitarr/commit/5504677e8b7e58a11f203f2ab564255ceef7d44b))
- *(rules)* Add edit custom rules UI with card state-swap pattern ([c693a9a](https://github.com/Ghent/capacitarr/commit/c693a9ac1d1eb5bd65dd27411b3bed599128925d))
- *(ui)* V-motion presets, virtual scrolling, disk group sparkline ([0076e13](https://github.com/Ghent/capacitarr/commit/0076e13645c9c9d1dabc14d4384e25b324227b19))
- *(ui)* Replace disk group bar+sparkline with gauge arc ([f67f70e](https://github.com/Ghent/capacitarr/commit/f67f70e251f939430c3a103bbce41c5e3b1d8739))
- *(ui)* Add target/threshold pointer markers on gauge arc ([7870189](https://github.com/Ghent/capacitarr/commit/787018922d7f0ff6b5f7f441c76a7d322734c182))
- *(ui)* Gauge pulse fix, responsive disk group grid ([730ee1b](https://github.com/Ghent/capacitarr/commit/730ee1bbe29bbeced825e9399d9574ad5682b23d))
- *(integrations)* Add Jellystat integration for Jellyfin analytics ([fb1c12f](https://github.com/Ghent/capacitarr/commit/fb1c12fa1c69456691f93fc3787f414fc0332094))
- *(enrichment)* Add enrichment observability and match rate logging ([647c779](https://github.com/Ghent/capacitarr/commit/647c779e7fb44ea64136f5c295b14c5f72940c23))
- *(backup)* Rework import modes to merge/sync with per-item sync ([204d9e4](https://github.com/Ghent/capacitarr/commit/204d9e47810cad09c3de628cd3f60792dd84e97a))
- *(backup)* Add full-section import preview with field-level diffs ([92f81f6](https://github.com/Ghent/capacitarr/commit/92f81f69d0b52414eca6884c730fe7c45bd4ea5b))
- *(backup)* Add stepper import flow with inline diff view ([ee30ad6](https://github.com/Ghent/capacitarr/commit/ee30ad6d4ee5d726db4069b4947c05db65318043))
- *(collections)* Add collection deletion data model and Radarr resolver ([750def3](https://github.com/Ghent/capacitarr/commit/750def35c7a2781a7b53c1d49d4a62f93ed62c18))
- *(collections)* Add collection expansion in poller and deletion pipeline ([ad89d2a](https://github.com/Ghent/capacitarr/commit/ad89d2ae3b7b2850f1d1b72713805061baf64a48))
- *(collections)* Add collection enrichment from Plex, Jellyfin, and Emby ([8340d05](https://github.com/Ghent/capacitarr/commit/8340d05baf94ff7ad01bf238a76437f3af75ce53))
- *(collections)* Add collection indicators to frontend components ([78ef10f](https://github.com/Ghent/capacitarr/commit/78ef10f844763ae809061f13806a952dfe201541))
- *(collections)* Add integration settings toggle for collection deletion ([dc5ba91](https://github.com/Ghent/capacitarr/commit/dc5ba91d007bf7f135d4f3d5f63e2c282ad4a00d))
- *(collections)* Add collection context to notification digest ([856a5c4](https://github.com/Ghent/capacitarr/commit/856a5c4a0d89e10e0318f421efa88e8fa6d9a27a))
- *(migration)* Trigger engine run after 1.x → 2.0 migration ([e957ffc](https://github.com/Ghent/capacitarr/commit/e957ffcfe9b98bb8ab34229e8b42cde016f65307))
- *(dashboard)* Reorder queue cards — deletion first ([a6ccfd6](https://github.com/Ghent/capacitarr/commit/a6ccfd66c7456cefa8670aa46d970eb6cc56d1ca))
- Mode-aware sparkline with ghost series, evaluated band, pulse ([d94076c](https://github.com/Ghent/capacitarr/commit/d94076c3fb92c09b2cce20006f1f3b833276084a))

### 🐛 Bug Fixes

- *(frontend)* Complete overseerr to seerr rename in frontend ([5ae3e16](https://github.com/Ghent/capacitarr/commit/5ae3e16b2c160b2d7ce2e3de41395fcfae6b6a3e))
- *(migration)* Redesign 1.x → 2.0 migration workflow ([e5249cb](https://github.com/Ghent/capacitarr/commit/e5249cb2cc012014bc27657c9d6b8e0c21ed8409))
- *(insights)* Resolve chart color parsing and remove unusable charts ([5a1dca4](https://github.com/Ghent/capacitarr/commit/5a1dca418aa38608fa94b127b9fcc944d9c94b95))
- *(preview)* Persist media cache to database for restart recovery ([91531a4](https://github.com/Ghent/capacitarr/commit/91531a47f53eb7fee42a3c54ac4c95aaa5bbddb7))
- *(poller)* Fix approval queue population and ClearQueue cross-contamination ([6ba18d9](https://github.com/Ghent/capacitarr/commit/6ba18d912fe7ae22f93a9b9d403c755e2cb85712))
- *(poller)* Use EventBus for run triggers and reset timer on settings change ([9322636](https://github.com/Ghent/capacitarr/commit/932263640b735bfbbf8333ac78d114dd24d7302a))
- *(db)* Merge media_cache migration into v2 baseline ([4d572b0](https://github.com/Ghent/capacitarr/commit/4d572b0f719dc36a68f0cd91e3ddecf7ceabf1cd))
- *(rules)* Extract shared validation and fix Update() missing validation ([fc7446f](https://github.com/Ghent/capacitarr/commit/fc7446fd638028b7d5a3b1708610492e73cec16d))
- Resolve goconst and prettier lint issues ([5ac40e6](https://github.com/Ghent/capacitarr/commit/5ac40e68f80d745a3ef9d6df42d21e24ebdcc5a6))
- *(rules)* Remove global rules concept and add radio group component ([21da2a1](https://github.com/Ghent/capacitarr/commit/21da2a133018723d6ec3ae6422b183ab4171041b))
- *(integrations)* Fix error display, add enable toggle, remove unfinished features ([a217649](https://github.com/Ghent/capacitarr/commit/a21764916db8d6ac9157cb94140427c6b2c90f61))
- *(ui)* Adaptive sparkline y-axis, label collision, date range sync ([84c2222](https://github.com/Ghent/capacitarr/commit/84c2222fb71187092589384b503672c1a8c9596f))
- *(ui)* Register GaugeChart in ECharts plugin ([e3a70b7](https://github.com/Ghent/capacitarr/commit/e3a70b78c3a3286a3575854a08a77171dd530f71))
- *(ui)* Replace speedometer pointers with small triangle carets ([b9bd4f8](https://github.com/Ghent/capacitarr/commit/b9bd4f825ca0c53b99ce882f2fa84cc5ca9492ae))
- *(ui)* Replace speedometer pointers with subtle arc nubs ([46fe3e5](https://github.com/Ghent/capacitarr/commit/46fe3e508294d2b1b7baecac2c819b84e4f162dd))
- *(ui)* Space threshold markers on inner/outer edges of gauge arc ([f7b7f25](https://github.com/Ghent/capacitarr/commit/f7b7f25142308d8c2f038d373544dade6169caba))
- *(ui)* Push outer threshold triangle further from arc edge ([bfb2a84](https://github.com/Ghent/capacitarr/commit/bfb2a84f0a1a8cd139936396b46c0a35eaaed338))
- *(ui)* Remove threshold triangle markers from gauge ([88dac02](https://github.com/Ghent/capacitarr/commit/88dac0248713333d7df045d7f74c2b843e3b0e37))
- *(ui)* Use rgba for gauge pulse animation instead of oklch var ([a539863](https://github.com/Ghent/capacitarr/commit/a53986386e4ead4a82050814fbd2a82d11939a21))
- *(enrichment)* Aggregate watch data across all Jellyfin/Emby users and match by TMDb ID ([4baecbc](https://github.com/Ghent/capacitarr/commit/4baecbcf6efdf6789b7b86c178145433fb562765)) — reported by @Thundernerd ([#3](https://github.com/Ghent/capacitarr/issues/3))
- *(enrichment)* Wire Tautulli enricher via TMDb→RatingKey map ([72ba1bf](https://github.com/Ghent/capacitarr/commit/72ba1bfc9760152a877da3eace7f939ec7cadc9e))
- *(db)* Add missing TableName() for MediaCache singleton ([a2eb2e4](https://github.com/Ghent/capacitarr/commit/a2eb2e4ebd1bcd6b2bb0b3e57afc304a891f7d75))
- *(rules)* Fix CreatableCombobox dropdown in edit mode ([d77e8be](https://github.com/Ghent/capacitarr/commit/d77e8be964332cf4e219c4829004f880d59f54f8))
- *(rules)* Preserve enabled state when editing a rule ([9f95829](https://github.com/Ghent/capacitarr/commit/9f95829406e9b2fc2f542b284be4caad4ca01554))
- *(engine)* Show run completion time instead of start time ([dcdf120](https://github.com/Ghent/capacitarr/commit/dcdf1204ff8d441bf4b4bf3ab98eefd5872409c6))
- *(integrations)* Resolve poster URLs against *arr base URL ([d4b6582](https://github.com/Ghent/capacitarr/commit/d4b6582938bb761b7a46c4930b549a79f84b03ae))
- *(approval)* Await engineFetchStats before fetching approval queue ([023fbce](https://github.com/Ghent/capacitarr/commit/023fbceb5f23f30baf13fe0a157f072b2e76c898))
- *(enrichment)* Aggregate episode watch data into parent series for Jellyfin and Emby ([52a469a](https://github.com/Ghent/capacitarr/commit/52a469a45fb40422415ec33e5adc414248db9464)) — reported by @Thundernerd ([#4](https://github.com/Ghent/capacitarr/issues/4))
- *(migration)* Persist 1.x scoring weights to scoring_factor_weights table ([80770d1](https://github.com/Ghent/capacitarr/commit/80770d1e0d82e197d508fee93669b848b21546b4))
- *(ci)* Resolve noctx lint violations and Makefile CI parity ([733cbdf](https://github.com/Ghent/capacitarr/commit/733cbdfe8db280a4bb6c25385366907aaf5dd19f))
- *(site)* Correct broken dashboard image reference ([8a0c5ab](https://github.com/Ghent/capacitarr/commit/8a0c5ab24470469aae377e73a1794d57dae22470))
- *(ui)* Use invisible pseudo-element for switch touch targets ([9d3eb3e](https://github.com/Ghent/capacitarr/commit/9d3eb3e318a225ac28ebdbe3e93dbfa0d270ead0))
- *(frontend)* Resolve browser console errors and warnings ([2b07205](https://github.com/Ghent/capacitarr/commit/2b0720551c8bd576728fbf13548069f12032aed2))
- *(migration)* Overhaul 1.x→2.0 migration safety and correctness ([ea1be22](https://github.com/Ghent/capacitarr/commit/ea1be226508538892e48d34749e1e9de8fd1ce41))
- *(dashboard)* Move axisPointer cross config to tooltip ([d04a85f](https://github.com/Ghent/capacitarr/commit/d04a85f227a50287d978b7426e6c12567c571b5f))
- Add post-migration schema fixup for existing databases ([569d7e7](https://github.com/Ghent/capacitarr/commit/569d7e7485e59616f2a75327d3a2424ac22f8475))
- *(dashboard)* Replace auto-refresh timer with SSE-driven updates ([f983140](https://github.com/Ghent/capacitarr/commit/f9831408bf150f0dd33b8a20ba87a7c38afc124c))
- *(notifications)* Add dry-run digest subscription gate ([0348ba1](https://github.com/Ghent/capacitarr/commit/0348ba1513c47a185b53b41b6a5c581f2ec40b4f))
- *(db)* Resolve SQLite 'database is locked' errors with WAL mode ([293ff6d](https://github.com/Ghent/capacitarr/commit/293ff6d2e1f7f58127aca005ef6d33b30692d316))
- *(ci)* Use correct trivy image from ghcr.io ([343f618](https://github.com/Ghent/capacitarr/commit/343f618d891b738457dfac474e816c0ce66a6761))
- *(deletion)* Clear queue on execution mode change ([ddb3575](https://github.com/Ghent/capacitarr/commit/ddb357599f3cb3cfa04649f47f8bbf994d0055a3))
- *(engine)* Exclude inapplicable scoring factors from evaluation ([9f8e677](https://github.com/Ghent/capacitarr/commit/9f8e67730dbe5728931d4d5b17adafaa6b7e3503)) — reported by @tomislavf ([#6](https://github.com/Ghent/capacitarr/issues/6)) ([#7](https://github.com/Ghent/capacitarr/issues/7))
- *(jellystat)* Use x-api-token header instead of Authorization Bearer ([dc4466e](https://github.com/Ghent/capacitarr/commit/dc4466eefa481b83b7653522e96ac8497fc3999f)) — reported by @tomislavf ([#5](https://github.com/Ghent/capacitarr/issues/5))
- *(library)* Make Shows filter display seasons grouped by show ([d693205](https://github.com/Ghent/capacitarr/commit/d693205b7b1a55e0c58f103f549d9d9fee0c723f)) — reported by @tomislavf ([#9](https://github.com/Ghent/capacitarr/issues/9))
- *(library)* Improve shows/seasons UX across library management ([2481a30](https://github.com/Ghent/capacitarr/commit/2481a308e89c8b12bed3960d927952465afbd8c9)) — reported by @tomislavf ([#9](https://github.com/Ghent/capacitarr/issues/9))
- *(ui)* Misc UI fixes — filters, selection, score colors, deletion priority ([f7ee6ca](https://github.com/Ghent/capacitarr/commit/f7ee6caa4c3252c072132f9448b0283ce079af9f)) — reported by @tomislavf ([#9](https://github.com/Ghent/capacitarr/issues/9))
- *(ui)* Resolve poster dimming in deletion priority grid view ([b1c4c5b](https://github.com/Ghent/capacitarr/commit/b1c4c5b8d7cc075fb14bafa8d9c24fd79fa609e6)) — reported by @tomislavf ([#10](https://github.com/Ghent/capacitarr/issues/10))
- *(library)* Filter media type buttons by configured integrations ([63a306b](https://github.com/Ghent/capacitarr/commit/63a306bbbccace10d618090462aedef10edf4248)) — reported by @tomislavf ([#9](https://github.com/Ghent/capacitarr/issues/9))
- *(engine)* Exclude scoring factors when integrations are broken ([e73b3f4](https://github.com/Ghent/capacitarr/commit/e73b3f4ec4810ab297d01486ef284412ec0f244a))
- *(engine)* Only count enricher errors toward capability failure ([41f96b0](https://github.com/Ghent/capacitarr/commit/41f96b0644c4cc861ceb74746f191588ce20383a))
- *(engine)* Remove Layer 2 from RequestPopularityFactor ([40554e6](https://github.com/Ghent/capacitarr/commit/40554e67c8493a7e2f898a7278b25e8057f89d8d))
- *(seerr)* Fix connection test and request count aggregation ([d8fde58](https://github.com/Ghent/capacitarr/commit/d8fde58477594aca53eb8c73aefe364b8bcc0a2d))
- *(integrations)* Add collection autocomplete for Jellyfin and Emby ([51293e4](https://github.com/Ghent/capacitarr/commit/51293e42a347fb88b5a5cc4dbd3942738946725e)) — reported by @tomislavf
- *(tracearr)* Use correct Public API endpoints verified from source ([b6fe029](https://github.com/Ghent/capacitarr/commit/b6fe029fa631e6aefa43c368e84efc556818cf15)) — reported by @tomislavf
- *(changelog)* Reclassify feat(docs) commits as docs in git-cliff ([93f5017](https://github.com/Ghent/capacitarr/commit/93f5017795cb5713846c88bd425c73e56d6e4ba2))
- *(integrations)* Use correct v-model binding for modal switches ([e19149a](https://github.com/Ghent/capacitarr/commit/e19149aca2e6d7cc868f34cb3884f9fae3a5a5fe)) — reported by @tomislavf ([#8](https://github.com/Ghent/capacitarr/issues/8))
- *(lint)* Remove invalid golangci-lint v2 config fields ([9d7cf60](https://github.com/Ghent/capacitarr/commit/9d7cf6071ba3273bc5f0eebd5e2b6cce29c390b9))
- *(lint)* Add config verify to all golangci-lint Makefile targets ([1ee653f](https://github.com/Ghent/capacitarr/commit/1ee653f9cb82341f879cbeb12da70f53caf86bac))
- *(ci)* Use correct trivy-action version tag ([66bfb7b](https://github.com/Ghent/capacitarr/commit/66bfb7bb4ee0ac55fa38351f33235b1d5fb474aa))
- *(site)* Handle pnpm install in Cloudflare build environment ([3eec191](https://github.com/Ghent/capacitarr/commit/3eec1917d75f91bc8d59a44c61845528903195fc))
- *(site)* Fix pnpm detection in Cloudflare build ([f40c0af](https://github.com/Ghent/capacitarr/commit/f40c0af935d851765c7a1155fa01ebe7982b3f5a))
- *(site)* Use Cloudflare's built-in pnpm instead of corepack ([22792dd](https://github.com/Ghent/capacitarr/commit/22792dd47b06853ce613e68ffcff9e9583a087e0))
- *(site)* Self-install pnpm when not available in build env ([ae25d56](https://github.com/Ghent/capacitarr/commit/ae25d56b4d700d32c58c1d1f7ffbf303c60f60ad))
- *(site)* Simplify build script — install pnpm unconditionally ([4bb3eba](https://github.com/Ghent/capacitarr/commit/4bb3eba7cd2a7d18f933fa494a6030da7a3f3522))
- *(site)* Update remaining GitLab references and fix link rewriting ([4ed55ef](https://github.com/Ghent/capacitarr/commit/4ed55efed7d64dc05d357d73bf006d8ed924b400))
- *(site)* Correct Quick Start link path on landing page ([89bca13](https://github.com/Ghent/capacitarr/commit/89bca133f7e9e0a961cf79491957ed702776b0ab))
- *(site)* Use neutral color for GitHub icon in RepoStats ([20fde09](https://github.com/Ghent/capacitarr/commit/20fde09a75599613fc06e22b646606ffde3fa64c))
- *(site)* Remove npm install -g pnpm from site build script ([20733f1](https://github.com/Ghent/capacitarr/commit/20733f1e203bc8856b0365f3fc2475098516c1f8))
- *(frontend)* Complete overseerr to seerr rename in frontend ([2e10f85](https://github.com/Ghent/capacitarr/commit/2e10f8562c91fb901e44d8a0a0e474cd20d68d3d))
- *(migration)* Redesign 1.x → 2.0 migration workflow ([43c3a1e](https://github.com/Ghent/capacitarr/commit/43c3a1e4b1d61aa7e0bb5ec0ed26bef4e5a685ba))
- *(insights)* Resolve chart color parsing and remove unusable charts ([729a7e8](https://github.com/Ghent/capacitarr/commit/729a7e82cde2b121eb0c8171abd18f6cea793503))
- *(preview)* Persist media cache to database for restart recovery ([5240db4](https://github.com/Ghent/capacitarr/commit/5240db4b57380dd5c5dfc8eb79c56b73799917c5))
- *(poller)* Fix approval queue population and ClearQueue cross-contamination ([10cb4fb](https://github.com/Ghent/capacitarr/commit/10cb4fb7fe7959dba1dd07ee523483e7dcc7c7f0))
- *(poller)* Use EventBus for run triggers and reset timer on settings change ([1ec2582](https://github.com/Ghent/capacitarr/commit/1ec25820094be6f7328881725830210787d382e1))
- *(db)* Merge media_cache migration into v2 baseline ([54b7330](https://github.com/Ghent/capacitarr/commit/54b7330680cee38ce128c2efb714b4e4f73772ce))
- *(rules)* Extract shared validation and fix Update() missing validation ([92358a9](https://github.com/Ghent/capacitarr/commit/92358a93541797d4a29da9c77052704457a199dc))
- Resolve goconst and prettier lint issues ([b85226d](https://github.com/Ghent/capacitarr/commit/b85226dfe18536de89f047a97a70830bef8c5db9))
- *(rules)* Remove global rules concept and add radio group component ([36956f6](https://github.com/Ghent/capacitarr/commit/36956f6081f4f14976fee4f6dffec6b76664e5db))
- *(integrations)* Fix error display, add enable toggle, remove unfinished features ([529acfa](https://github.com/Ghent/capacitarr/commit/529acfa349e623fd6100ec238b1d272d05acfded))
- *(ui)* Adaptive sparkline y-axis, label collision, date range sync ([6acdebe](https://github.com/Ghent/capacitarr/commit/6acdebe04ed55320331e8e753a100f1af883856d))
- *(ui)* Register GaugeChart in ECharts plugin ([efb9eea](https://github.com/Ghent/capacitarr/commit/efb9eead840ff041137d31677334672f29befa20))
- *(ui)* Replace speedometer pointers with small triangle carets ([ccd08e7](https://github.com/Ghent/capacitarr/commit/ccd08e7ea7824f95f8632ba5ce51c764d8408d11))
- *(ui)* Replace speedometer pointers with subtle arc nubs ([0d72a24](https://github.com/Ghent/capacitarr/commit/0d72a24149e7d881ee7601bf99d7ed2d42f3c50c))
- *(ui)* Space threshold markers on inner/outer edges of gauge arc ([7c46460](https://github.com/Ghent/capacitarr/commit/7c464604afbd8457b40de5854076a4ebad5afa0a))
- *(ui)* Push outer threshold triangle further from arc edge ([abe5849](https://github.com/Ghent/capacitarr/commit/abe5849d1953fc2d914ec758f73a683afc399881))
- *(ui)* Remove threshold triangle markers from gauge ([75fb0d9](https://github.com/Ghent/capacitarr/commit/75fb0d9dc89a40bae8db80d6a2a61fb0ccfd9610))
- *(ui)* Use rgba for gauge pulse animation instead of oklch var ([69a1c9c](https://github.com/Ghent/capacitarr/commit/69a1c9c23f1bfbfd1d211b9e842823fbc56073b4))
- *(enrichment)* Aggregate watch data across all Jellyfin/Emby users and match by TMDb ID ([e3fb52a](https://github.com/Ghent/capacitarr/commit/e3fb52a8d810663f94e465833578d181e9993b02)) — reported by @Thundernerd ([#3](https://github.com/Ghent/capacitarr/issues/3))
- *(enrichment)* Wire Tautulli enricher via TMDb→RatingKey map ([1da5b75](https://github.com/Ghent/capacitarr/commit/1da5b7572e0775aca59267838e671d5c5c0ae8d1))
- *(db)* Add missing TableName() for MediaCache singleton ([0dec246](https://github.com/Ghent/capacitarr/commit/0dec246d81e538c484768be7386f30df08f5ba86))
- *(rules)* Fix CreatableCombobox dropdown in edit mode ([cfb197f](https://github.com/Ghent/capacitarr/commit/cfb197f4456ca5a55d30d9c7b1d975c1bcfa4670))
- *(rules)* Preserve enabled state when editing a rule ([01980a7](https://github.com/Ghent/capacitarr/commit/01980a7d373a9707331d99725b092a1b0ae8af43))
- *(engine)* Show run completion time instead of start time ([af4d915](https://github.com/Ghent/capacitarr/commit/af4d9152e4745b9d09130acbc0a6f78c3bdd5124))
- *(integrations)* Resolve poster URLs against *arr base URL ([42807f9](https://github.com/Ghent/capacitarr/commit/42807f900c3d559dc53cbc6acfecd91af98cddd6))
- *(approval)* Await engineFetchStats before fetching approval queue ([439910d](https://github.com/Ghent/capacitarr/commit/439910d468085c6de9fec408e3b38bc3ec0b9faf))
- *(enrichment)* Aggregate episode watch data into parent series for Jellyfin and Emby ([9bf19f7](https://github.com/Ghent/capacitarr/commit/9bf19f73cb1e5b191a514a2b6dc60be6b49b851b)) — reported by @Thundernerd ([#4](https://github.com/Ghent/capacitarr/issues/4))
- *(migration)* Persist 1.x scoring weights to scoring_factor_weights table ([207670d](https://github.com/Ghent/capacitarr/commit/207670dd131f5dd87ea4d2acac86bd41ca8d63a2))
- *(ci)* Resolve noctx lint violations and Makefile CI parity ([cd64073](https://github.com/Ghent/capacitarr/commit/cd640732fe33a24ac5b9c1bacb1d8217a66110e6))
- *(site)* Correct broken dashboard image reference ([cad7a50](https://github.com/Ghent/capacitarr/commit/cad7a50960f5b36f3ad71a4a2a8196e62bc94a55))
- *(ui)* Use invisible pseudo-element for switch touch targets ([9b73a6c](https://github.com/Ghent/capacitarr/commit/9b73a6c9b9cf5c351b39193085f3fa6811f10f64))
- *(frontend)* Resolve browser console errors and warnings ([febdad8](https://github.com/Ghent/capacitarr/commit/febdad85c29c66b153ad0fca56450996c27c7ef7))
- *(migration)* Overhaul 1.x→2.0 migration safety and correctness ([acda87b](https://github.com/Ghent/capacitarr/commit/acda87b4b8ae603a05e704dbaacaaefd58c73d09))
- *(dashboard)* Move axisPointer cross config to tooltip ([e937dc6](https://github.com/Ghent/capacitarr/commit/e937dc639df84a49cd0ead1ee96749003ffc65ed))
- Add post-migration schema fixup for existing databases ([416c046](https://github.com/Ghent/capacitarr/commit/416c046ba09787f84ecb4257c864aac4b4e4e421))
- *(dashboard)* Replace auto-refresh timer with SSE-driven updates ([83080a6](https://github.com/Ghent/capacitarr/commit/83080a62426d7b5bc8c8391dc7a61a678e6756d1))
- *(notifications)* Add dry-run digest subscription gate ([dec21f3](https://github.com/Ghent/capacitarr/commit/dec21f3f29335e4b2ab976b560b57e78add1e602))
- *(db)* Resolve SQLite 'database is locked' errors with WAL mode ([10ec06f](https://github.com/Ghent/capacitarr/commit/10ec06f2115932b359febc6b87c7fe81b192694c))
- *(ci)* Use correct trivy image from ghcr.io ([a574858](https://github.com/Ghent/capacitarr/commit/a574858b1a1fbbb605df9eae09af8349038f8ab1))

### 🛡️ Security

- *(phase-8)* Complete Phase 8 polish, testing & documentation ([a7f68fa](https://github.com/Ghent/capacitarr/commit/a7f68fa62b52cd1dfe636c6ce83bb480f171c126))
- *(security)* Add pre-release OWASP ZAP baseline for v2.0.0 ([2adadcf](https://github.com/Ghent/capacitarr/commit/2adadcf78082ba1e086ba5e8b738904cbce08e47))
- *(deps)* Pin all Docker images and eliminate curl-pipe-to-shell ([4775b59](https://github.com/Ghent/capacitarr/commit/4775b599c1581607f4fc306829458380b11aedb0))
- Comprehensive codebase audit ([8ad40b2](https://github.com/Ghent/capacitarr/commit/8ad40b215f54a46e11c567268c63e3a1445d98bc))
- Full codebase audit — security, docs, and code quality ([b6eadc1](https://github.com/Ghent/capacitarr/commit/b6eadc19bc77d485e533a61959f66efdbb94ae3e))
- *(phase-8)* Complete Phase 8 polish, testing & documentation ([2bbce07](https://github.com/Ghent/capacitarr/commit/2bbce07a775050ddb3211d08957e785115a4123c))
- *(security)* Add pre-release OWASP ZAP baseline for v2.0.0 ([14a28fc](https://github.com/Ghent/capacitarr/commit/14a28fc36416916f54df3f16b4bf63f3c5dad1ba))

### Refactor

- *(integrations)* [**breaking**] Rename overseerr → seerr ([ebe7cc5](https://github.com/Ghent/capacitarr/commit/ebe7cc582f6669517366874814797842a14ccc54))
## [1.10.0] - 2026-03-18

### 🚀 Features

- *(approval)* Add dismiss and clear queue endpoints ([2eae821](https://github.com/Ghent/capacitarr/commit/2eae821920c126a1ee854519de0997e4dc606eab))
- *(approval)* Allow force-delete in dry-run mode ([29a54b2](https://github.com/Ghent/capacitarr/commit/29a54b20f61c5f12cf239c8b6b9c5e3366b6c00a))
- *(preview)* Remove deleted items from library in real-time via SSE ([0c94fcf](https://github.com/Ghent/capacitarr/commit/0c94fcf4d2eda9f4443b1e3590566daf498f24a5))
- *(preview)* Add queue status indicators to library and deletion priority views ([8982f0d](https://github.com/Ghent/capacitarr/commit/8982f0d6d39587fd34fe676da73ad83c828d218e))
- *(deletion)* Add queue cancellation and listing API ([f1a1bbe](https://github.com/Ghent/capacitarr/commit/f1a1bbe95d9bdc11d180cefed56a4801304cbc60))
- *(ui)* Split approval queue into separate approval and deletion cards ([1894f92](https://github.com/Ghent/capacitarr/commit/1894f9236007ef680f396342ee6fccabce65ce41))
- *(ui)* Replace poster queue status pill with full-width banner ([01103f1](https://github.com/Ghent/capacitarr/commit/01103f1032144b2d9eaa05f98af05c1bced8a8c5))

### 🐛 Bug Fixes

- *(security)* Override h3 to >=1.15.6 for SSE injection and path traversal CVEs ([218da0e](https://github.com/Ghent/capacitarr/commit/218da0e6129b8a63d1bc1ec2b09219eb43aa2836))
## [1.9.0] - 2026-03-17

### 🚀 Features

- *(rules)* Add rule filter and manual force-delete ([59fa846](https://github.com/Ghent/capacitarr/commit/59fa846037ae8cb32b37c25d8630d3fdb5a9841d))
- *(library)* Add Library Management page with force-delete UI ([ba0affd](https://github.com/Ghent/capacitarr/commit/ba0affd3336fa65435853d5478ad58fb0804c565))
- *(library)* Replace pagination with virtual scrolling and add sort controls ([d62caf4](https://github.com/Ghent/capacitarr/commit/d62caf42a2e2fd1652c3e36306456a9ba7b704c8))
- *(settings)* Expand poll interval options from 1m to 24h ([4a12385](https://github.com/Ghent/capacitarr/commit/4a123858577303e72081cd0364299985ed428502))

### 🐛 Bug Fixes

- *(rules)* Use model-value for checkbox state in rule filter ([89599c4](https://github.com/Ghent/capacitarr/commit/89599c44b4537ec44d4d669c93630f73c3b5ba2a))
- *(rules)* Add selection UI to both grid and table view modes ([6e992da](https://github.com/Ghent/capacitarr/commit/6e992da7476e1e9971da52f7b725d118ff69148e))
- *(integrations)* Map tmdbId, originalLanguage, and releaseDate from *arr APIs ([fcba26a](https://github.com/Ghent/capacitarr/commit/fcba26aded8c6f2c2f1bb7c0522b48afce71e9e1)) — reported by @avikingr ([#2](https://github.com/Ghent/capacitarr/issues/2))
- *(scoring)* Normalize all ratings to 0–10 scale ([11cf6de](https://github.com/Ghent/capacitarr/commit/11cf6de38e26fe5abfc82ee377ee594a51051f1d))
- *(library)* Use UiDialog instead of missing UiAlertDialog for force-delete confirmation ([03e914d](https://github.com/Ghent/capacitarr/commit/03e914d895a02fb9cab0c67724e1841180578aa8))
## [1.8.0] - 2026-03-16

### 🚀 Features

- *(ci)* Add Discord release notification and settings tab persistence ([ee5b8f7](https://github.com/Ghent/capacitarr/commit/ee5b8f70768fadd7326cf7deb7d0fe6343b0a8a6))

### 🐛 Bug Fixes

- *(ci)* Remove static release header so git-cliff notes are used ([81fcd7f](https://github.com/Ghent/capacitarr/commit/81fcd7f9284b88a338e08976f74df10440a27fa8))
- *(ui)* Set page title to Capacitarr ([603a0c0](https://github.com/Ghent/capacitarr/commit/603a0c0ac09c810563f9957526cd9dcbed4b262c))
## [1.7.0] - 2026-03-16

### 🚀 Features

- *(backup)* Overhaul import robustness with upsert, validation, and interactive resolution ([17d2915](https://github.com/Ghent/capacitarr/commit/17d2915f5223aaab4df66503367f1d9405e515f4))

### 🐛 Bug Fixes

- *(ui)* Use modelValue instead of checked for reka-ui v2 Checkbox ([2eb84e9](https://github.com/Ghent/capacitarr/commit/2eb84e9814cf0c5a05258311d7e410b6732bde59))
- *(login)* Remove misleading placeholder text from login form ([5c2cf71](https://github.com/Ghent/capacitarr/commit/5c2cf71f4781c2b1d3871635b966d269dd2418fe))

### 🛡️ Security

- Comprehensive code audit — service layer, modularization, consistency ([31776b7](https://github.com/Ghent/capacitarr/commit/31776b7e1d4b1ba710a2cbfeb3e37dc3c0384254))
- *(security)* Update ZAP DAST baseline to 2026-03-16 ([87b24d0](https://github.com/Ghent/capacitarr/commit/87b24d058e985664e097f8567b314aa97e7fc63e))
## [1.6.0] - 2026-03-16

### 🚀 Features

- *(disk-groups)* Add user-defined disk size override ([31c8f9c](https://github.com/Ghent/capacitarr/commit/31c8f9c0e4344a120f24114904b335dce91ba13b))
- *(dashboard)* Add contextual empty states and integration error banner ([07929f8](https://github.com/Ghent/capacitarr/commit/07929f8495671daf864f85dde03c5b3ce94301a3))
- *(rules)* Add PB (petabyte) unit option for disk size override ([248a889](https://github.com/Ghent/capacitarr/commit/248a8898e4075dcfee0c23121bcfef925b596e8b))
- *(disk-groups)* Extract DiskGroupService, add integration badges, fix orphan cleanup ([fda8c00](https://github.com/Ghent/capacitarr/commit/fda8c005cd1d96c363e20f0204ba422b529b80b1))

### 🐛 Bug Fixes

- *(dashboard)* Compact override input, auto-save clear, error banner redesign ([12f86cb](https://github.com/Ghent/capacitarr/commit/12f86cb4b4fe675c3f0acdb6d39c99d939db5ca5))
- *(dashboard)* Move error banner to app layout, verify hero cards ([650c155](https://github.com/Ghent/capacitarr/commit/650c155c576f206787e473c0ca5bc5f94c6afcdb))
- *(settings)* Fix GORM nil handling when clearing disk size override ([2b4bb01](https://github.com/Ghent/capacitarr/commit/2b4bb010242dbe6ccf6c943d6b8f0d349991f2f4))
- *(rules)* Fix override clear not updating UI without page refresh ([5ea1aac](https://github.com/Ghent/capacitarr/commit/5ea1aac3cc76729fcbc80a9319b286654a70e9d4))
- *(ui)* Move integration error banner below page titles ([a415390](https://github.com/Ghent/capacitarr/commit/a415390152a1667a5855bf60e5bfa1fa13691cb4))
- *(poller)* Clean orphan disk groups when all integrations fail ([f4c134b](https://github.com/Ghent/capacitarr/commit/f4c134b2eebe00c20a845478ae6906a3e27f6069))
- *(integrations)* Clear stale error on update, refresh banner via SSE ([b746345](https://github.com/Ghent/capacitarr/commit/b746345afaf5d57afe0618a41747c1cadb94205c))
## [1.5.3-rc.3] - 2026-03-15

### 🐛 Bug Fixes

- *(site)* Resolve mermaid diagram overlap on pages with multiple diagrams ([34a8cca](https://github.com/Ghent/capacitarr/commit/34a8cca68d17ea003255fa562a0e394129000601))
- *(site)* Replace ELK layout engine with dagre to fix diagram overlap ([67af9fd](https://github.com/Ghent/capacitarr/commit/67af9fdda18fff59faac28d970c05d414ae1ae2f))
- *(poller)* Normalize Windows backslash paths from *arr APIs ([75839c2](https://github.com/Ghent/capacitarr/commit/75839c2b5ef1c95dc6312216cf1176fbef57a80e))
## [1.5.2] - 2026-03-10

### 🐛 Bug Fixes

- *(docs)* Remove breakout layout, fix edge label pills, split large diagrams ([d7719cf](https://github.com/Ghent/capacitarr/commit/d7719cfac6c00b4e478a5fefc7814b5054c65075))
## [1.5.1] - 2026-03-10

### 🐛 Bug Fixes

- *(site)* Rename ProseCode to ProsePre for Nuxt UI v4 and strip duplicate headings ([64a352e](https://github.com/Ghent/capacitarr/commit/64a352ef64ccdfc39e5fbbfe8f3488299ce77b57))
- *(site)* Scale mermaid diagrams to full width and remove duplicate descriptions ([16aab9e](https://github.com/Ghent/capacitarr/commit/16aab9e25caf1e30213014725b08cdd10bc138aa))
- *(site)* Strip inline SVG dimensions for responsive mermaid diagrams ([3af3462](https://github.com/Ghent/capacitarr/commit/3af3462fe5119a817b86c8d37e39b84fc19ca5eb))
- *(security)* Add nonce-based CSP for inline scripts ([7769920](https://github.com/Ghent/capacitarr/commit/776992013638c76a94a85fb751d4629ae4023be8))
- *(site)* Restore code block styling and add mermaid breakout layout ([c0eed01](https://github.com/Ghent/capacitarr/commit/c0eed01d04a44eaeaa800ed2608957a8aa3cc43a))
## [1.5.0] - 2026-03-10

### 🚀 Features

- *(deletion)* Add SSE deletion progress events ([15e9741](https://github.com/Ghent/capacitarr/commit/15e97412627fa295e37276b315139ec594d4d101))
- *(ui)* Add real-time deletion progress indicator and sparkline updates ([ec52ce1](https://github.com/Ghent/capacitarr/commit/ec52ce142c62aa509e7560a0acb82c7eea80ddd2))
- *(notifications)* [**breaking**] Add Apprise support and remove Slack ([fd255df](https://github.com/Ghent/capacitarr/commit/fd255df5ac366116c881d1dc9c502dfb28220dc7))
- *(ui)* Add Apprise notification channel support and remove Slack ([5100fd1](https://github.com/Ghent/capacitarr/commit/5100fd155dd52ba97380443d6f67b6d0439b8d10))
- *(backup)* Add settings export/import and remove rules portability ([ddd1c04](https://github.com/Ghent/capacitarr/commit/ddd1c04546e27a0abfdc7e20e529fb582e9ce1a9))
- *(ui)* Add settings backup/restore and remove rules import/export ([39bcf31](https://github.com/Ghent/capacitarr/commit/39bcf3105184bd513ef7f7940771f503497d913e))
- *(enrichment)* Add watchlist/favorites enrichment from Plex, Jellyfin, and Emby ([2ecb823](https://github.com/Ghent/capacitarr/commit/2ecb8236a4e16863bddb74e36242ae93eb19ca80))
- *(rules)* Add collection name rule field with autocomplete ([81a35ef](https://github.com/Ghent/capacitarr/commit/81a35ef79541cd18a0e84c886dd3f14b688fc08d))
- *(pwa)* Add Progressive Web App support for mobile home screen install ([02ca05a](https://github.com/Ghent/capacitarr/commit/02ca05a553d578d49df6b43e7a35e68c0723a39e))
- *(ui)* Add per-integration scoring weight override mockup ([b245527](https://github.com/Ghent/capacitarr/commit/b2455278c10006d2a40d2ff562e3ebf4e13053f1))
- *(site)* Add sidebar navigation ordering and fix security/ naming conflict ([77da624](https://github.com/Ghent/capacitarr/commit/77da624ae625ca14be046a0fffa19307b532f85b))

### 🐛 Bug Fixes

- *(ci)* Increase Node.js heap for pages job ([6dd994e](https://github.com/Ghent/capacitarr/commit/6dd994ebc374c1723242e64a5d75f4ba56942619))
- *(site)* Badge spacing, grouping, and duplicate heading on docs page ([1f3afb4](https://github.com/Ghent/capacitarr/commit/1f3afb4a640a58870778f2341fc9a45337ba669b))
- *(site)* Center badges, add donation hearts, add custom favicon ([933ebbe](https://github.com/Ghent/capacitarr/commit/933ebbe8d53936d49c23c7ee276937484facf341))
- *(site)* Badge centering, duplicate header, favicon 404 ([fa0dac3](https://github.com/Ghent/capacitarr/commit/fa0dac3f6890f7ed2cb02fb3c85b009c88dd6f40))
- *(engine)* Attribute approval-mode deletions to engine run stats ([98a81c9](https://github.com/Ghent/capacitarr/commit/98a81c952019b725b6dea8586b0d9bd6272bde13))
- *(ci)* Harden lint config, add typecheck, make security scans blocking ([b67d388](https://github.com/Ghent/capacitarr/commit/b67d3882995c0b160218e28d1f3bd469a1be1151))

### 🛡️ Security

- *(docker)* Harden Alpine runtime image ([25dc821](https://github.com/Ghent/capacitarr/commit/25dc8213e44db9ef3f63bc87d14ee4229741fed6))
- *(security)* Add security headers, scanning tools, response limits, clean tests ([df9b6e8](https://github.com/Ghent/capacitarr/commit/df9b6e84ef11a67f2d78b0f46f742d94035a18ed))
- *(security)* Add Trivy image scan, security regression tests, test server hardening ([922bbdf](https://github.com/Ghent/capacitarr/commit/922bbdf5d042902e08e87dfb99f4763e57d88f24))
- *(security)* Add OWASP ZAP DAST scanning ([51c268b](https://github.com/Ghent/capacitarr/commit/51c268b86afb4ae4c63f20c1118ea0e218c515bd))
- *(security)* Add ZAP baseline report, DAST section, security badge ([d2877d1](https://github.com/Ghent/capacitarr/commit/d2877d1846befd811caa9137dc176fbfa71e480c))
- *(site)* Auto-discover docs and sync root project files ([0fa9474](https://github.com/Ghent/capacitarr/commit/0fa9474131ce63b3d8272496ee7257aa35fe3ff7))
## [1.4.0] - 2026-03-09

### 🚀 Features

- *(site)* Add mermaid rendering, search, and screenshot refresh ([eb9c5d6](https://github.com/Ghent/capacitarr/commit/eb9c5d6e40c6bcddff64eaacf64cd700e8f1cdc4))

### 🐛 Bug Fixes

- *(auth)* Align cookie path with BASE_URL for subdirectory deployments ([29a9a9a](https://github.com/Ghent/capacitarr/commit/29a9a9aaf0229899060761ca24b79246a5867f77))
- *(ui)* Sort seasons by number instead of lexicographically ([9085445](https://github.com/Ghent/capacitarr/commit/9085445f9a258643ac25678016eee51775274f93))
## [1.3.0] - 2026-03-08

### 🚀 Features

- *(ui)* Add donation popover to app navbar ([593fb69](https://github.com/Ghent/capacitarr/commit/593fb69ce84585d8533c151f27ed376e423b3e0d))
- *(ui)* Use random cat/dog icon for donation button ([71ca3eb](https://github.com/Ghent/capacitarr/commit/71ca3eb0b19489e4825048d5409a78234298205b))

### 🐛 Bug Fixes

- *(site)* Badges, about section, footer icons, donation popover ([4bb429a](https://github.com/Ghent/capacitarr/commit/4bb429ae7237a6e39d21e537ac9eea90db601b6e))
- *(auth,approval)* BASE_URL login redirect and approval queue threshold clearing ([e5a34ac](https://github.com/Ghent/capacitarr/commit/e5a34ac2d2d2a41d8814f7a7c07a794e2332e2a2))
- *(ci)* Disable BuildKit provenance to remove unknown/unknown manifest entry ([e61a090](https://github.com/Ghent/capacitarr/commit/e61a09075c457927eccb7b57cceebed6e5f7c2a4))
## [1.2.2] - 2026-03-08

### 🐛 Bug Fixes

- *(ci)* Use alpine+crane for Docker mirror jobs ([b3548e0](https://github.com/Ghent/capacitarr/commit/b3548e07e59b6a8499198707db8c666da986a714))
## [1.2.1] - 2026-03-08

### 🐛 Bug Fixes

- *(ci)* Use POSIX sh for Docker CI scripts ([02eab40](https://github.com/Ghent/capacitarr/commit/02eab403726c863a111981df1d6e383a4e71d3ec))
## [1.2.0] - 2026-03-08

### 🚀 Features

- *(ci)* Add multi-registry Docker publishing to Docker Hub and GHCR ([fa3e1ac](https://github.com/Ghent/capacitarr/commit/fa3e1acaad0f00bb80e321f0941c3bc324826f5e))

### 🐛 Bug Fixes

- *(docs)* Constrain shields.io badge sizing on pages site ([e9f6579](https://github.com/Ghent/capacitarr/commit/e9f6579f8728c3d06868b64258596a2e3ba43192))
- Runtime subdirectory reverse proxy support via HTML rewriting ([a1668f2](https://github.com/Ghent/capacitarr/commit/a1668f20c08dae92595b72ea36bc7e89dc96c367))
- *(frontend)* Resolve subdirectory proxy cosmetic issues ([95c974a](https://github.com/Ghent/capacitarr/commit/95c974a528240ceabddbb935c7ea80ed6724690b))
## [1.1.0] - 2026-03-08

### 🚀 Features

- Fix engine mode switching, add social links, notification triggers, shields.io badges ([6494d44](https://github.com/Ghent/capacitarr/commit/6494d4412354bb13b260cbe0d035361ce1bcb6c5))
## [1.0.0] - 2026-03-07

### 🚀 Features

- *(notifications)* Make in-app notifications always-on ([735c234](https://github.com/Ghent/capacitarr/commit/735c2349c40e1ad7948b16744d803fa1059ca795))
- Add features and polish (Phase 3) ([5705d53](https://github.com/Ghent/capacitarr/commit/5705d53b9fbfcd78a66b358bbaefb7e823066862))
- Complete 1.0.0 pre-release cleanup (phases 2-5) ([08ed33f](https://github.com/Ghent/capacitarr/commit/08ed33f6d2f4ffab6d6eadf38e5537e4b87bbfc9))
- Complete all remaining plan steps ([6b9907a](https://github.com/Ghent/capacitarr/commit/6b9907a309b23ecab3bd223c49ad22e6162f601a))

### 🛡️ Security

- 1.0.0 pre-release cleanup ([14cae5d](https://github.com/Ghent/capacitarr/commit/14cae5d162d19848332a695057f0676ee182d7f0))
## [1.0.0-rc.12] - 2026-03-07

### 🐛 Bug Fixes

- *(notifications)* Gate approval-mode cycle digest by OnApprovalActivity ([53434a9](https://github.com/Ghent/capacitarr/commit/53434a932f0851b0ade8aca9e74ad795c8cc4137))
## [1.0.0-rc.11] - 2026-03-07

### 🚀 Features

- *(notifications)* Add event system foundation for notification overhaul ([9a8e319](https://github.com/Ghent/capacitarr/commit/9a8e319faee65604768f0bfd5854555dd7445c86))
- *(notifications)* Implement notification overhaul (Phase 1.6-7) ([a50a8e6](https://github.com/Ghent/capacitarr/commit/a50a8e644c4ab2a74f047b7ca33038b2e1c06825))
- *(notifications)* Add approval activity toggle and toggle descriptions ([a5e7cf6](https://github.com/Ghent/capacitarr/commit/a5e7cf61db65d3f1b6907e3ab6c3ade6bf3d216b))

### 🐛 Bug Fixes

- *(frontend)* Remove @click.prevent on MediaPosterCard component emits ([a6aafb4](https://github.com/Ghent/capacitarr/commit/a6aafb4925d89c84784684dc1ad9c7ebcdf304d8))
- *(notifications)* Persist OnApprovalActivity toggle and report freed bytes in approval mode ([94a4121](https://github.com/Ghent/capacitarr/commit/94a412124627e2174f266dd271f2d3ca4f8f1347))

### 🛡️ Security

- *(plans)* Mark service layer remediation plan as complete (Phases 7-10) ([b4a3d9d](https://github.com/Ghent/capacitarr/commit/b4a3d9d8250e34a6ebf850b82facb951dbbe9854))
## [1.0.0-rc.9] - 2026-03-07

### 🚀 Features

- *(ui)* Add NumberField and Combobox shadcn-vue components ([805d893](https://github.com/Ghent/capacitarr/commit/805d893b4fca2e62520f27fa1d4e1088c4f877be))
- *(rules)* Add custom rules import/export ([b3e8a35](https://github.com/Ghent/capacitarr/commit/b3e8a352cdb104f8a0cb3f2c4b681fe5e99c3393))

### 🐛 Bug Fixes

- *(ui)* Use zone colors on threshold slider instead of primary gradient ([50be5e4](https://github.com/Ghent/capacitarr/commit/50be5e45b3177b71baf697e7c9acbaa46090307c))
- *(ui)* Raise slider thumb z-index above zone color overlays ([36c8f94](https://github.com/Ghent/capacitarr/commit/36c8f9470f8692f72fd399c00cc0cddc73016076))
- *(ui)* Correct target thumb selector and enlarge threshold thumbs ([1669982](https://github.com/Ghent/capacitarr/commit/1669982560648c0fe6a6070d6e386e74acda313e))
- *(security)* Upgrade Go 1.25 → 1.26 to resolve 4 stdlib vulnerabilities ([3ab190c](https://github.com/Ghent/capacitarr/commit/3ab190c990632a1214a205c0271fd57419af2a07))

### ⚡ Performance

- *(ci)* Add Docker volume caching for Go and Node dependencies ([7709e63](https://github.com/Ghent/capacitarr/commit/7709e6328cb285c7d57e336ba214ec19e081f1cb))

### 🛡️ Security

- Add make ci gate to release script ([1ad7882](https://github.com/Ghent/capacitarr/commit/1ad7882ceb9ba968d2a19618bbca1289752692bd))
## [1.0.0-rc.8] - 2026-03-06

### 🐛 Bug Fixes

- *(lint)* Use NewRequestWithContext in test files ([277f558](https://github.com/Ghent/capacitarr/commit/277f55809d606350501ca672f75b412f16699b1f))
## [1.0.0-rc.7] - 2026-03-06

### 🚀 Features

- Add poster URL plumbing for grid view (Phase 1) ([5f01060](https://github.com/Ghent/capacitarr/commit/5f01060c4e8099eaef832cea82d6d21e5cc317f9))
- *(frontend)* Add grid/list view toggle with poster cards (Phase 2) ([72eedd8](https://github.com/Ghent/capacitarr/commit/72eedd8f4fc98273070cdfe954b7e199fa4ff4d9))
- *(frontend)* Add selection checkboxes and season badges to grid cards (Phase 3) ([7fbcd58](https://github.com/Ghent/capacitarr/commit/7fbcd585e244c2d7ffb16a80256612164fdd11cb))
- *(frontend)* Add season popover for show cards in grid view (Phase 3) ([dcc2e9d](https://github.com/Ghent/capacitarr/commit/dcc2e9db993ce4ddd896f7da16f605bd9d7221b3))
- *(frontend)* Add deletion line divider and season popovers to preview grid ([50ecccb](https://github.com/Ghent/capacitarr/commit/50ecccbe18c43661b140645145eeae68c0b48a65))
- *(enrichment)* Add Plex as watch history enrichment source ([31c44b4](https://github.com/Ghent/capacitarr/commit/31c44b41dcd40324ccbc4f03c064ef1de1dad8cf))
- *(version)* Add Check Now button to update popup ([bf72c7a](https://github.com/Ghent/capacitarr/commit/bf72c7a4da4981ec0353d0c57f786139daa5d443))

### 🐛 Bug Fixes

- *(frontend)* Reposition card overlays to avoid title overlap ([605a817](https://github.com/Ghent/capacitarr/commit/605a81708c5530297d5a1a8fb243ca17ff886c34))
- *(frontend)* Snoozed grid unsnooze actions and preview infinite scroll ([2fa8bf2](https://github.com/Ghent/capacitarr/commit/2fa8bf256fe52ecb114cabb4fbe652936e1d86b0))
## [1.0.0-rc.6] - 2026-03-06

### 🚀 Features

- *(events)* Add event bus infrastructure and 34 typed event structs ([b284237](https://github.com/Ghent/capacitarr/commit/b28423748cf693e61dd910a5aa7d8a54ecce9fa7))
- *(events)* Add activity persister subscriber ([f830168](https://github.com/Ghent/capacitarr/commit/f830168471e17fc74d4cf5acbbc5131e5516a039))
- *(services)* Add core service layer — ApprovalService, DeletionService, AuditLogService, EngineService ([101082f](https://github.com/Ghent/capacitarr/commit/101082f62dc5d317c8789923408890b71c87c4c0))
- *(services)* Add secondary services and registry ([6b91961](https://github.com/Ghent/capacitarr/commit/6b9196140eab1e54c0906ea506010aa25cb0e641))
- *(events)* Add SSE broadcaster for real-time event streaming ([8905f0e](https://github.com/Ghent/capacitarr/commit/8905f0efc873b8e38f6de0b418cdfcac42a24fd9))
- Add frontend SSE composable, activity pruning to 7-day retention ([86002a9](https://github.com/Ghent/capacitarr/commit/86002a9f2586a1f7ef659a9e033f7418a787125c))
- *(notifications)* Add event bus subscriber for notification dispatch ([d1a9cc5](https://github.com/Ghent/capacitarr/commit/d1a9cc5552ab19d06d057e791b7ded8ebfd15074))
- *(frontend)* Update types and API endpoints for new schema ([d00c7ad](https://github.com/Ghent/capacitarr/commit/d00c7adee79acf2ff6d2105772cf7a2a2e863eea))
- *(frontend)* Add icon/color mapping for all 34 event types ([1e35936](https://github.com/Ghent/capacitarr/commit/1e35936a42be06ee24850d5501e6f644db5bfc0a))
- *(approval)* Add section jump navigation to approval queue ([197d716](https://github.com/Ghent/capacitarr/commit/197d716abbf90f16c44ebcfc6fc02aeb08d3e676))

### 🐛 Bug Fixes

- *(events)* Fix deadlock in concurrency stress test ([00b50c1](https://github.com/Ghent/capacitarr/commit/00b50c18253464657b00f57800a35ebe4687db97))

### Refactor

- *(db)* [**breaking**] Replace 18 incremental migrations with single clean baseline ([fafa409](https://github.com/Ghent/capacitarr/commit/fafa4094bc073f6b8b36ede7dba8ff83485dcdf8))
## [1.0.0-rc.5] - 2026-03-05

### 🚀 Features

- *(navbar)* Always-visible update icon with breathing animation ([b0c0980](https://github.com/Ghent/capacitarr/commit/b0c0980d5794371688fd531fb708724c017a02ad))

### 🐛 Bug Fixes

- *(test)* Resolve flaky test failures in routes package ([14d3e08](https://github.com/Ghent/capacitarr/commit/14d3e0827a3fcec725f5eeb9794bd03471bf3c92))
- *(dashboard)* Shrink activity scroll area to match sparkline height ([65ebcfa](https://github.com/Ghent/capacitarr/commit/65ebcfa388900ba9ba83093717d59e3c36135e64))
- *(dashboard)* Constrain activity scroll area height properly ([18f6579](https://github.com/Ghent/capacitarr/commit/18f6579cc0f92fdb530f8d9428a82a1075d11088))
- *(plex)* Use getRandomValues for UUID in non-secure contexts ([d281d5a](https://github.com/Ghent/capacitarr/commit/d281d5a74e4a0d69a88f49a0ca18b889cf8be47e)) — reported by @wulfe ([#1](https://github.com/Ghent/capacitarr/issues/1))
## [1.0.0-rc.4] - 2026-03-05

### 🚀 Features

- *(version)* Add update check endpoint with 6h cache ([2adf50c](https://github.com/Ghent/capacitarr/commit/2adf50ce762dfabf7ed34df3411273276746d09e))
- *(navbar)* Add update check indicator and Serenity slogan ([01fc236](https://github.com/Ghent/capacitarr/commit/01fc236651e4a48f705d371748efd245810303f0))
- *(engine)* Track deleted count per run with run-stats-ID approach ([a00b42e](https://github.com/Ghent/capacitarr/commit/a00b42efa1dea383214014dd6c94274bb19d1efe))
- *(engine)* Add history endpoint, remove audit/activity ([7b6f708](https://github.com/Ghent/capacitarr/commit/7b6f7080e372ce56b96760ab7739768180d1aa4e))
- *(dashboard)* Consolidate sparklines onto engine history data ([ba92422](https://github.com/Ghent/capacitarr/commit/ba92422611115ccd44930f05f5c73f216ed418df))
- *(approval)* Block approvals when deletions disabled, add orphan recovery ([cf9a3e5](https://github.com/Ghent/capacitarr/commit/cf9a3e56f402d065e935bbf0be9ad092d24a64b7))

### 🐛 Bug Fixes

- *(deps)* Override svgo and tar to resolve pnpm audit vulnerabilities ([7c20356](https://github.com/Ghent/capacitarr/commit/7c203561e6e09b3a48f64aecea900214d62f6d70))
- *(data)* Preserve disk group thresholds during data reset ([ea7f73b](https://github.com/Ghent/capacitarr/commit/ea7f73be287642ec5d76e8fee371b7a7f843e8af))
- *(frontend)* Replace bare catch blocks with console.warn logging ([b653de0](https://github.com/Ghent/capacitarr/commit/b653de0a30c4a93a5a0b14bf325f4f30fe80757c))
- Use Find+Limit instead of First for optional queries ([0c51f8b](https://github.com/Ghent/capacitarr/commit/0c51f8b2ef1cc8d41da0cf93a9ce448f881eea31))
- *(dashboard)* Use dateRange dropdown for sparkline labels and improve color contrast ([9c03735](https://github.com/Ghent/capacitarr/commit/9c037353fbc14c97858c8c39f0821a9034df8102))
- *(navbar)* Inline Serenity SVG so currentColor inherits text color ([837c651](https://github.com/Ghent/capacitarr/commit/837c651ad2a53103ef561443e005d633382a5eb4))
- *(dashboard)* Display sparkline timestamps in browser local timezone ([43edd0d](https://github.com/Ghent/capacitarr/commit/43edd0d10d27c4ece21cf5277f07af6c62eca528))
- Sparkline accuracy, tooltips, and visual quality ([e48d60c](https://github.com/Ghent/capacitarr/commit/e48d60c38cfe36e9de64cf9ba1322e2fbc4270c2))
## [1.0.0-rc.3] - 2026-03-05

### 🐛 Bug Fixes

- Resolve golangci-lint issues and align local linting with CI ([975bf6d](https://github.com/Ghent/capacitarr/commit/975bf6d6d076e32eac5e770fdc601a897b8b3b7f))
## [1.0.0-rc.2] - 2026-03-05

### 🚀 Features

- *(ui)* Truncate API keys and reposition effect badge ([23a98e4](https://github.com/Ghent/capacitarr/commit/23a98e43b744a8f13af808e776edc9098d8a427d))
- *(auth)* Add auth status endpoint and first-login setup UX ([ec7f68a](https://github.com/Ghent/capacitarr/commit/ec7f68a112285af7e5a0724bd034f85ee2660edd))
- *(ui)* Add DateDisplay component with date toggle and settings control ([c69af7e](https://github.com/Ghent/capacitarr/commit/c69af7eb1fa3ece45969e1d302e4ac3a7b703809))
- *(plex)* Reimplement OAuth flow client-side and remove backend proxy ([a239c73](https://github.com/Ghent/capacitarr/commit/a239c73b588c3f7051602ddbd289d89347ab2ec8))
- *(rules)* Add lastplayed, requestedby, incollection, watchedbyreq rule fields with date-aware operators ([75b787d](https://github.com/Ghent/capacitarr/commit/75b787db75eb17bf64964e1f326906a18d6d87ae))
- *(approval)* Add approval queue with approve/reject endpoints and UI column ([d707eaf](https://github.com/Ghent/capacitarr/commit/d707eafd3028cae2094b25d659802ef0ea4ec3f9))
- *(approval)* Add snooze mechanism with configurable duration and auto-clear ([48dab85](https://github.com/Ghent/capacitarr/commit/48dab850f3c358ab6c202cc87bd1f6a6dac6887f))
- *(approval)* Add snooze states and undo UI for approval workflow ([8fa13f5](https://github.com/Ghent/capacitarr/commit/8fa13f5491b5d62883f9cad51db9b80087c843dc))
- Readarr full support, fix undo/run-now/capacity-chart, approval card enhancements ([23a95ff](https://github.com/Ghent/capacitarr/commit/23a95ff9923e9885cd8318af84228b81461298e9))
- *(approval)* Move checkboxes to right of snooze icon and add season-level selection ([392b8f8](https://github.com/Ghent/capacitarr/commit/392b8f8adfa48469ca18d9e56f32c9c0a1d90321))
- *(approval)* Add approve/snooze buttons to individual season rows ([e045bc8](https://github.com/Ghent/capacitarr/commit/e045bc81b3bc1bf8273b0b32fa31dae4eb600e52))
- *(engine)* Prefer season-level audit entries over show-level for granular approval ([148268c](https://github.com/Ghent/capacitarr/commit/148268c3bb0757b209b823339adbfac047315d52))
- *(site)* Add GitLab repo stats widget to header ([df19889](https://github.com/Ghent/capacitarr/commit/df19889d90bc379a0871d8549ad34c0b9479d3d1))

### 🐛 Bug Fixes

- Resolve TypeScript strict mode issues from Phase 7 review ([be6399d](https://github.com/Ghent/capacitarr/commit/be6399df4a27098beb277d566e3f47bc2322af4a))
- *(i18n)* Disable optimizeTranslationDirective to suppress deprecation warning ([8a45e67](https://github.com/Ghent/capacitarr/commit/8a45e677cbc99164ef2efa52eeb15cfed3d4956e))
- *(rules)* Include lastplayed in conflict detection and map date-aware operators ([3c76126](https://github.com/Ghent/capacitarr/commit/3c76126a6b471e6ca098f2c8b0ac789d77c50332))
- *(rule-builder)* Replace combobox with free-text input and suggestion dropdown ([8a5a26f](https://github.com/Ghent/capacitarr/commit/8a5a26f06a6b75d729203a10b1153dc6113a7de0))
- *(settings)* Group exact dates toggle with timezone and clock format ([2f83b52](https://github.com/Ghent/capacitarr/commit/2f83b52ee95ca3e72e7a0323654e25e91700c35b))
- *(approval)* Reorder v-if chain to check snooze before pending approval ([9a8fe97](https://github.com/Ghent/capacitarr/commit/9a8fe97943654b9753ed092c65cdf6f10d7545c0))
- *(approval)* Simplify snooze display to compact icons without timestamp ([720bb22](https://github.com/Ghent/capacitarr/commit/720bb227f94dbbdfaebc3a2bd71b848788228c21))
- *(rules)* Skip snoozed items when calculating deletion line index ([14d25ee](https://github.com/Ghent/capacitarr/commit/14d25ee3d5936a780ebcdf3eb0472e19e8f6294d))
- Normalize dry_run to dry-run across frontend and backend ([6f7bd8c](https://github.com/Ghent/capacitarr/commit/6f7bd8c7b8c6a02385bc4503f2f6ad1ddf6502ab))
- *(settings)* Show masked API key placeholder when key exists but is hashed ([5b2002e](https://github.com/Ghent/capacitarr/commit/5b2002efdd4f75b436d44e63bf2edb892734746e))
- Standardize error responses, fix cache lifecycle, improve error logging ([77ce154](https://github.com/Ghent/capacitarr/commit/77ce154f9d5dd62811508e654bb44e94e16f9bfe))
- *(approval)* Show season approve/snooze buttons and align size column ([87f13e3](https://github.com/Ghent/capacitarr/commit/87f13e357b0a23c25898c6d833691bb3b1793f26))
- Correct site and docs content accuracy ([e116e51](https://github.com/Ghent/capacitarr/commit/e116e510f33a57f5f7bda2c842b44eced206cd23))
- *(site)* Replace Nuxt UI Docs TOC link with GitLab repo link ([e7c262d](https://github.com/Ghent/capacitarr/commit/e7c262d2e42f5ad8855284f9c95a0cd563dc07a9))
## [1.0.0-rc.1] - 2026-03-03

### 🐛 Bug Fixes

- *(deps)* Update golang.org/x/net to v0.51.0 (GO-2026-4559) ([164d22d](https://github.com/Ghent/capacitarr/commit/164d22d2a5c8779f326f89906ab117c8b54c1f08))
- Include package-lock.json and frontend version in release script ([37eabc2](https://github.com/Ghent/capacitarr/commit/37eabc28c38b4bed4cfa609b5aed935ecfab5871))
## [0.1.2] - 2026-03-03

### 🐛 Bug Fixes

- *(ci)* Add release_notes.md to .gitignore ([3bc13cc](https://github.com/Ghent/capacitarr/commit/3bc13cc1661f31c21dd5de938b87ed13a91c9b6d))
## [0.1.1] - 2026-03-03

### 🐛 Bug Fixes

- *(ci)* Use goreleaser v2 hook syntax (strings, not maps) ([e1db455](https://github.com/Ghent/capacitarr/commit/e1db4556d1f23b438f4d20e8c52a41caf63aebc4))
## [0.1.0] - 2026-03-03

### 🚀 Features

- Complete Phase 2 Core Backend Engine ([7f5ec46](https://github.com/Ghent/capacitarr/commit/7f5ec468af750136a35f39c8c20edf12c36097e0))
- Complete Phase 3 Data Aggregation & Logic ([e9de2cd](https://github.com/Ghent/capacitarr/commit/e9de2cdf79fb4b75fc2630ac1f702b23ce28479b))
- Complete Phase 4 Frontend Foundation ([cbbdceb](https://github.com/Ghent/capacitarr/commit/cbbdcebd26b2833c6797be3d5bd01d2bb8f6d5c7))
- Complete Phase 5 Premium Data Visualization ([9947f82](https://github.com/Ghent/capacitarr/commit/9947f820483f1774da5f80c8c17a2107aef7386f))
- Complete Phase 6 Deployment and multi-stage container ([3c04908](https://github.com/Ghent/capacitarr/commit/3c049087e67a9743ff48b8375cef6aefb9461206))
- Complete Phase 1 Real Data ([e2b2bfe](https://github.com/Ghent/capacitarr/commit/e2b2bfea29f59fe7bc06883531ba7ff0839eb5ce))
- *(db)* Replace AutoMigrate with Goose migration framework ([f3b296b](https://github.com/Ghent/capacitarr/commit/f3b296b461d67119ea6cbf407f7fc53abc35827a))
- Add reverse proxy & auth header support ([628f3e8](https://github.com/Ghent/capacitarr/commit/628f3e894ddb92c106d1286893e55cc4e75118a2))
- Add configurable poll interval and restructure settings into tabs ([c577844](https://github.com/Ghent/capacitarr/commit/c5778441336239353c27773955731145ac7a7cd1))
- *(auth)* Add password change endpoint ([13e8b89](https://github.com/Ghent/capacitarr/commit/13e8b896cec5cf2e26bcf3660ae7bf8c8be11f74))
- *(auth)* Add API key authentication support ([b7aae55](https://github.com/Ghent/capacitarr/commit/b7aae556ea371d7a608949bfa563d6e6fa7e5ed7))
- Wire integrations enrichment and add service-specific rule fields ([ecab144](https://github.com/Ghent/capacitarr/commit/ecab144f03a462b253a1c18ed786a1e161c207fc))
- *(audit)* Add show/season grouping with collapsible tree view ([e26b848](https://github.com/Ghent/capacitarr/commit/e26b848be48dc3736d1db7b15bfb79379a299447))
- *(ui)* Comprehensive visual design polish ([b0897d9](https://github.com/Ghent/capacitarr/commit/b0897d9e2a975347899fe84c1e3ded2515ecb08e))
- *(settings)* Add per-integration contextual help ([691ee23](https://github.com/Ghent/capacitarr/commit/691ee23c75ed8764e1d53fd5101a3243fdc5b261))
- Add branded splash screen during app load ([30fd8ce](https://github.com/Ghent/capacitarr/commit/30fd8ceec28d703ab7e8902554decc6f89b76b03))
- Add version display in navbar and API version endpoint ([4fc3b8b](https://github.com/Ghent/capacitarr/commit/4fc3b8b97cfe303e6cccc8d9184d56dcd3f55a7c))
- *(settings)* Refactor into 4 tabs with Advanced and Security ([157d2fc](https://github.com/Ghent/capacitarr/commit/157d2fcff174e80260eb0f455ebf829704aabe65))
- *(navbar)* Add engine control popover with mode toggle + run now ([150ef05](https://github.com/Ghent/capacitarr/commit/150ef05828482974b4db8e2a4a9322f5be9b7805))
- Add Readarr, Jellyfin, and Emby integration support ([acebf60](https://github.com/Ghent/capacitarr/commit/acebf60928fe6db02913b3c71e0bd876d1f97839))
- *(engine)* Redesign indicator to separate mode from status ([08ab89d](https://github.com/Ghent/capacitarr/commit/08ab89dc77f66ab430bafe15327d4da9c79b0cd6))
- *(engine)* Persist engine run stats to SQLite ([8aec436](https://github.com/Ghent/capacitarr/commit/8aec436797cd21eb06a0bce0ff2082446634f416))
- Implement Phase 1 cascading rule builder ([151c466](https://github.com/Ghent/capacitarr/commit/151c466a990df40db30c487dd394f375b352c265))
- *(rules)* Add value autocomplete and conflict indicators (Phase 2 + 3) ([7762f2f](https://github.com/Ghent/capacitarr/commit/7762f2f1c2f9533944cad48442c9c73ffa96353f))
- *(rules)* Add 'takes effect on next run' note to card description ([648b869](https://github.com/Ghent/capacitarr/commit/648b869eb18497bf6362b81766b0a2853bd391e0))
- *(rules)* Show service type in rule list (e.g. 'Radarr: selene') ([6fbfa52](https://github.com/Ghent/capacitarr/commit/6fbfa52d494df81581f83457c04be66ae6fd5b69))
- Add search and filter capabilities to Live Preview and Audit Log ([bfe1b43](https://github.com/Ghent/capacitarr/commit/bfe1b4388ec8003093ef2de0119cb74910501bcb))
- *(rules)* Improve effect color distinction with wider spectrum and emoji icons ([4eca960](https://github.com/Ghent/capacitarr/commit/4eca96049a2cc112e4d9898a96f85a8cc2dae901))
- *(tables)* Add sticky headers and sortable columns to preview and audit tables ([d77fe3b](https://github.com/Ghent/capacitarr/commit/d77fe3b8f9ec3fb73cd50e2c16dd8648716ea16e))
- Move execution mode and tiebreaker to settings, add preset descriptions ([4bc8a92](https://github.com/Ghent/capacitarr/commit/4bc8a92278a0a7b7882ccbacb4efc3e90f259098))
- *(preview)* Add deletion priority line and disk context to live preview ([298211f](https://github.com/Ghent/capacitarr/commit/298211fa6561550aeeadf4a740f2dd41fc111867))
- *(settings)* Add clear all scraped data button to Advanced tab ([8c95a08](https://github.com/Ghent/capacitarr/commit/8c95a08e62b380d68c9a0b8e5deb9dcbf9875a24))
- *(ui)* Increase navbar opacity, rename Availability to Series Status, add About popover ([549c249](https://github.com/Ghent/capacitarr/commit/549c249ba37c81ebbedf2ac0dfff007b43d84543))
- *(dashboard)* Reorder layout, enhance engine activity card ([3a54e10](https://github.com/Ghent/capacitarr/commit/3a54e1069eb826e7cd8fc69a9089e5a1d2dd3499))
- *(dashboard)* Add lifetime stats scorecards with cumulative counters ([2374f8b](https://github.com/Ghent/capacitarr/commit/2374f8b97322bfa89ede05ec9a828ac9520a13cf))
- Remove item limits, add progressive scroll, wire Jellyfin/Emby enrichment ([697b1b5](https://github.com/Ghent/capacitarr/commit/697b1b551131570e5043e4cd781e5bf7e9ed88e5))
- *(ui)* Add tagline to navbar brand ([a94a8dd](https://github.com/Ghent/capacitarr/commit/a94a8dd8649e22ed96e4d871b1259e11dd2d6988))
- *(security)* Add rate limiting to login endpoint ([6c8f63c](https://github.com/Ghent/capacitarr/commit/6c8f63cc36f96e9e13275f9c8e0dfde058cad5e3))
- *(logging)* Add component tags and structured error fields to all slog calls ([16c20fb](https://github.com/Ghent/capacitarr/commit/16c20fb9d938a074d438530b2cb8970713b285de))
- *(logging)* Add comprehensive debug logging to engine, integrations, and cache ([6b395cf](https://github.com/Ghent/capacitarr/commit/6b395cff7283bed03a7a54f662cc59c15e7c2314))
- *(logging)* Add request ID generation, propagation, and startup config logging ([3c7141d](https://github.com/Ghent/capacitarr/commit/3c7141de6824b9a551540b9d652269232b4790c5))
- *(api)* Add cleanup history endpoint for sparkline chart ([83beb40](https://github.com/Ghent/capacitarr/commit/83beb405fb631937bb62a3e82f3f49ea818894d4))
- *(ui)* Add cleanup sparkline chart to dashboard engine activity card ([4222db9](https://github.com/Ghent/capacitarr/commit/4222db99f8f3f3afeeafbba49b254462b3e49988))
- *(a11y)* Add ARIA labels, focus-visible styles, and semantic landmarks ([f7b075c](https://github.com/Ghent/capacitarr/commit/f7b075ce318d1af97edc1280ec8d0eaf4a1d594e))
- *(ui)* Add rule order disclaimer and navbar language selector ([e117c02](https://github.com/Ghent/capacitarr/commit/e117c02cf08876b353cba10b6f254826d8fc7754))
- *(i18n)* Add 18 new language translations and complete existing ones ([1533d57](https://github.com/Ghent/capacitarr/commit/1533d57bc7509df524fa7f6aa0946313345d16ab))
- Complete all remaining plan items ([344ae48](https://github.com/Ghent/capacitarr/commit/344ae481317ca2e05d9da2c4c0c44bc9e754a8b4))
- UI polish pass — conflict detection, connection banner, i18n, and UX improvements ([dd7a5d1](https://github.com/Ghent/capacitarr/commit/dd7a5d15586ea9cc75254e849c32ca45cd1b9bf6))
- Polish pass round 2 — deletion toggle fix, about card, backup docs ([855b222](https://github.com/Ghent/capacitarr/commit/855b222da7e2c091b16ebcc7da082256f26eba5f))
- Comprehensive UI polish pass ([be538ad](https://github.com/Ghent/capacitarr/commit/be538adc7cfe273ed0bb145f119d27b7efc281fa))
- *(site)* Replace MkDocs with Nuxt UI v4 project site ([5f97a4a](https://github.com/Ghent/capacitarr/commit/5f97a4ac3bc5884143827b86b2e13ff162903fe5))
- *(site)* Complete project site with visual polish and custom domain support ([f79562c](https://github.com/Ghent/capacitarr/commit/f79562c7ad18ff38216feda29f124bd2e0fd4aa6))
- Add linux/arm64 multi-arch Docker support ([ad85fc7](https://github.com/Ghent/capacitarr/commit/ad85fc72ebc48cb4ac6d5b355d146321d143c3b4))

### 🐛 Bug Fixes

- *(poller)* Add atomic concurrency guard to prevent overlapping poll runs ([edf9769](https://github.com/Ghent/capacitarr/commit/edf976974198ccd05c5a40717c7a59d1155afa4a))
- *(db)* Fix baseline migration for existing databases ([64ae743](https://github.com/Ghent/capacitarr/commit/64ae743255a60268b6f7d6562c9f8433aaadcc2c))
- *(fonts)* Use @fontsource/geist-sans and geist-mono instead of geist ([aea30a7](https://github.com/Ghent/capacitarr/commit/aea30a7739619f23623f69130c77fce75227c2d2))
- *(ui)* Fix score bars, slider track, card borders, and sparkline colors ([b41268c](https://github.com/Ghent/capacitarr/commit/b41268cc6c83725200c0ee55adcedfead5ea5288))
- *(ui)* Comprehensive visual polish overhaul ([a38f44e](https://github.com/Ghent/capacitarr/commit/a38f44e8fcac467b9e94ddb8af73188e92c90957))
- Resolve broken design system and add touch support ([2501d99](https://github.com/Ghent/capacitarr/commit/2501d99bc120ae6f39f366f748b3796f7e710c81))
- *(toast)* Raise z-index to z-[100] to render above dialogs ([8800fdc](https://github.com/Ghent/capacitarr/commit/8800fdcf25117e27bae2d4838c80fe08059cb4ca))
- Safety guards and UX feedback fixes ([94b52ec](https://github.com/Ghent/capacitarr/commit/94b52ec9725a3b6cadfe046b2a60dbdbce7df002))
- Engine mode switch, overseerr error msg, and follow-up fixes ([74a8f41](https://github.com/Ghent/capacitarr/commit/74a8f41774b9d9ac90515f02c3e90bc09b6661f0))
- *(db)* Add goose annotations to migration 00005 ([2ee5c66](https://github.com/Ghent/capacitarr/commit/2ee5c66224fa047f81759f6fd216aca449a17666))
- *(rules)* Add rule numbers and type prefix to service dropdown ([7e17199](https://github.com/Ghent/capacitarr/commit/7e171996b9c1032db4c65126a455d8acf3ae22a2))
- *(preview)* Improve show/season grouping and left-align season chevron ([9734aa7](https://github.com/Ghent/capacitarr/commit/9734aa7b6ff13a3b8c532880337b253948c3e68f))
- *(preview)* Hide show entries with no seasons in preview ([068cb84](https://github.com/Ghent/capacitarr/commit/068cb84d0475b1420290a22048e63c3ed298c6c3))
- *(preview)* Collapse seasons by default in live preview ([ceb29bd](https://github.com/Ghent/capacitarr/commit/ceb29bd4b5463726b71a62d5fb00d52e7762633a))
- *(poller)* Deduplicate audit log entries across engine runs ([5b5bb86](https://github.com/Ghent/capacitarr/commit/5b5bb86b6628c5333fcb2040729f30f9f5e5ca1a))
- *(audit)* Move season chevron next to title, matching live preview layout ([5e0444b](https://github.com/Ghent/capacitarr/commit/5e0444bf63f77a7bf683e4a15b97c49ce7893fe2))
- *(ui)* Unify disk group color logic between dashboard and scoring engine ([45b22bb](https://github.com/Ghent/capacitarr/commit/45b22bb616a5949642d353ef4c544b9c2a2ef31f))
- *(preview)* Dynamic item limit based on bytesToFree ([2b8498b](https://github.com/Ghent/capacitarr/commit/2b8498b74c6b73e0b7d67feaea63cec7c8576cb2))
- *(auth)* Increase bcrypt cost to 12 for stronger brute-force resistance ([99d4504](https://github.com/Ghent/capacitarr/commit/99d4504bc28e660688e27b9dcaf2027e663409a1))
- *(auth)* Prevent first-user bootstrap race condition ([de1fb3e](https://github.com/Ghent/capacitarr/commit/de1fb3ee7718922fc058b8642610a5573155eba8))
- *(security)* Hash API keys instead of storing plaintext ([dffe869](https://github.com/Ghent/capacitarr/commit/dffe86984aa1d3a4c22dae94f1affa9ae41b66ae))
- *(security)* Sanitize error responses, add input validation and warnings ([9a646f6](https://github.com/Ghent/capacitarr/commit/9a646f61f906694154dca3dc57e966ad977c9dba))
- *(frontend)* Eliminate all any types with proper TypeScript interfaces ([159b18d](https://github.com/Ghent/capacitarr/commit/159b18dd6af47b9e3e60baaa1c144a0de0128dbe))
- *(frontend)* Remove console.error statements from production code ([75994b8](https://github.com/Ghent/capacitarr/commit/75994b838550dc5a7def271778a9a71f61aa7db3))
- *(css)* Eliminate !important overrides using specificity ([91cbbc0](https://github.com/Ghent/capacitarr/commit/91cbbc0292f28a920b5ffc12d6a0a50e7b402f17))
- *(lint)* Resolve all ESLint warnings and errors ([3203bf8](https://github.com/Ghent/capacitarr/commit/3203bf8af6fb1962257f9d015f8cbef395b5e1c5))
- *(ui)* Update about card with correct repo link, author, and version info ([787e6fd](https://github.com/Ghent/capacitarr/commit/787e6fd8219f648949572a99e1b177b56ee84ed5))
- *(i18n)* Correct langDir path for @nuxtjs/i18n module ([170ef19](https://github.com/Ghent/capacitarr/commit/170ef19bd21bb66f79cdc04dd59a837eb4e08d3f))
- Align help page factor name with rules page slider label ([aa945a8](https://github.com/Ghent/capacitarr/commit/aa945a8c8309fcc246fa19764606f0e75aeadadc))
- Mask integration API keys on edit, preserve on save ([cd103ff](https://github.com/Ghent/capacitarr/commit/cd103ffde563063d496086aa95725f8a5428c833))
- Show masked API key as text in edit modal, clear on focus ([f303671](https://github.com/Ghent/capacitarr/commit/f3036711f8a166e02e04ab93aeffa7f1b289b829))
- Add debug logging to rule creation, ensure new rules enabled by default ([c295adf](https://github.com/Ghent/capacitarr/commit/c295adf0be9e9a7260c6087c9c5ed0e84f0d52bc))
- Ensure rule value sent as string, use debug log level for validation errors ([4f66638](https://github.com/Ghent/capacitarr/commit/4f666388901e967774c058551ae1e165ac0727c7))
- Add log level dropdown, deletion safety status, combobox UX improvements ([0af06c3](https://github.com/Ghent/capacitarr/commit/0af06c3867f86c8bbc1fe1471433b026476422f4))
- Deletion safety button shows correct state-dependent text and variant ([d9b5029](https://github.com/Ghent/capacitarr/commit/d9b5029017608ebd611109036063d9a89a144c6f))
- Improve deletion safety toggle language ([5bdce0d](https://github.com/Ghent/capacitarr/commit/5bdce0d0f95ef98dd8196ba8563bf4f54cbb4ecc))
- Prepend 'Current status:' to deletion safety messages ([57aa2db](https://github.com/Ghent/capacitarr/commit/57aa2dbf3686e0a687dbaaff5c27b085cb148a01))
- Wrap deletion toggle to prevent visual flip before confirmation ([6a49dd6](https://github.com/Ghent/capacitarr/commit/6a49dd6bec75413213db302f2ffd5e35c6496194))
- Deletion toggle uses @update:checked with nextTick for dialog ([91af28b](https://github.com/Ghent/capacitarr/commit/91af28ba14a3a19ee43609c9c1df29544ee755ad))
- *(ui)* Use model-value instead of checked for UiSwitch components ([cf57e30](https://github.com/Ghent/capacitarr/commit/cf57e302908f92caffd334277f51e31581403b22))
- *(rules)* Conflict detection should not flag rules on different fields ([b2957ea](https://github.com/Ghent/capacitarr/commit/b2957ea66138e40903845d1dd0dc1d14310c3457))
- Use 'Series Status' (with space) for score factor display name ([44e87f4](https://github.com/Ghent/capacitarr/commit/44e87f4ffec64aa1d9c3e7bae3e83c3c2300b1ff))
- Revert popover/dropdown to opaque bg, add CSS Ukraine flag to about card ([adc51a8](https://github.com/Ghent/capacitarr/commit/adc51a883f2e324d4f695f56dc68b012cfb81085))
- Notification popup scrolling — replace UiScrollArea with native overflow-y-auto div, simplify Ukraine flag to emoji only ([1014031](https://github.com/Ghent/capacitarr/commit/1014031623c46f510229b69d513cea8b1b51b0b8))
- Use Twemoji SVG for Ukraine flag (bundled locally), replace UiScrollArea with native scroll div for notifications ([19de2dd](https://github.com/Ghent/capacitarr/commit/19de2dd444ddc598c7942c9bc5688565c41529af))
- Deep code audit — fix broken tests, remove dead code, correct docs ([a3dfdfd](https://github.com/Ghent/capacitarr/commit/a3dfdfd8f9e81c70a8d9688b9d5107c31231a610))
- *(css)* Replace oklch relative color syntax with color-mix ([9d21e37](https://github.com/Ghent/capacitarr/commit/9d21e37088ab651b1b817bc3db7f881e9f01ebb1))
- *(ci)* Fix lint job failures and add tag pipeline rules ([89f6904](https://github.com/Ghent/capacitarr/commit/89f69042e8295650013b016c8d1dd16895524041))
- *(ci)* Remove typecheck linter and pin golangci-lint version ([d578bfa](https://github.com/Ghent/capacitarr/commit/d578bfad59b1f0ace62db7d60b78ac471c711065))
- *(ci)* Add git to changelog/goreleaser containers and fix job ordering ([d3ee867](https://github.com/Ghent/capacitarr/commit/d3ee8677338d902877c3e4c696dde9494cd6a4be))
- *(ci)* Use correct package manager for git-cliff (Debian) and add GIT_DEPTH: 0 ([628a73d](https://github.com/Ghent/capacitarr/commit/628a73dd99be6b6b072e335f27ba63b90e4feb07))
- *(ci)* Migrate golangci-lint config to v2 format ([9d9fa4f](https://github.com/Ghent/capacitarr/commit/9d9fa4fcb0a311ceaf4add780da7c103e90c4196))
- Resolve all ESLint errors and warnings ([c5f4d6e](https://github.com/Ghent/capacitarr/commit/c5f4d6e131cd789d724fbf1673a312ad881e5b58))
- Add commit preprocessor to normalize git revert format ([d78b3fa](https://github.com/Ghent/capacitarr/commit/d78b3fa3185c80bd41641f1b8f7aa1a3414b9188))
- *(ci)* Create embed placeholder for Go jobs and normalize revert commits ([6e40594](https://github.com/Ghent/capacitarr/commit/6e40594c195d03be63148845e6eb76779208b387))
- *(backend)* Resolve all 105 golangci-lint v2 issues ([63f4f1e](https://github.com/Ghent/capacitarr/commit/63f4f1eb994a6de24be9ee2d23609cc0fbda16c7))
- Add go:embed placeholder to make check target ([e917633](https://github.com/Ghent/capacitarr/commit/e9176338b94a584cf0302248d75e296e13526022))
- *(ci)* Remove -race flag from Go tests and add vue as dev dependency ([c79462e](https://github.com/Ghent/capacitarr/commit/c79462e2bcb011d76a9402f753c064ad76ebd47b))

### 🛡️ Security

- Add GitLab CI pipeline with lint, test, build, and security stages ([e544a68](https://github.com/Ghent/capacitarr/commit/e544a685de70d98d46eedb0e95168de1e1b1c253))

### ◀️ Revert

- Fix: deletion toggle uses @update:checked with nextTick for dialog ([e530030](https://github.com/Ghent/capacitarr/commit/e53003013051a7ce923ed6024139fc6b15d417e3))
