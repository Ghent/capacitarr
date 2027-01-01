/**
 * Approval queue composable — shared state for the approval workflow.
 * The approval_queue table is the single source of truth. Seasons are grouped
 * by show (e.g., "Big Mouth - Season 1" through "Big Mouth - Season 8" become
 * one group with 8 seasons). Titles are only for display: different media can
 * have the same one.
 *
 * State is stored via useState so it persists across page navigations
 * and is shared between components on the same page.
 */
import type { FetchError } from 'ofetch';
import { toast } from 'vue-sonner';
import {
  MODE_APPROVAL,
  EVENT_ENGINE_COMPLETE,
  EVENT_DELETION_SUCCESS,
  EVENT_DELETION_FAILED,
  EVENT_APPROVAL_ORPHANS_RECOVERED,
  EVENT_APPROVAL_BULK_UNSNOOZED,
  EVENT_APPROVAL_QUEUE_CLEARED,
  EVENT_APPROVAL_DISMISSED,
  EVENT_APPROVAL_RETURNED_TO_PENDING,
  EVENT_APPROVAL_APPROVED,
  EVENT_APPROVAL_REJECTED,
} from '~/constants';
import type { ApprovalQueueItem } from '~/types/api';
import { useFetchStatus } from './useFetchStatus';

export interface ApprovalGroup {
  key: string;
  showTitle: string;
  year?: number;
  type: 'show' | 'movie' | 'artist' | 'book' | string;
  totalSizeBytes: number;
  score: number;
  seasonCount: number;
  posterUrl?: string;
  seasons: ReadonlyArray<{
    title: string;
    sizeBytes: number;
    score: number;
    auditId: number | null;
    scoreDetails: string;
    type: string;
  }>;
  /** Flattened approval state for the whole group */
  state: 'pending' | 'snoozed' | 'approved';
  /** All approval queue IDs for this group, for approve/reject actions */
  auditIds: readonly number[];
  /** The apps that the items would be deleted through */
  integrationIds: readonly number[];
  snoozedUntil?: string;
  scoreDetails: string;
  /** Collection group name if this item is part of a collection deletion */
  collectionGroup?: string;
}

// Module-level flag: SSE handlers registered once globally.
let _approvalSseRegistered = false;

/** @internal */
export function _resetApprovalSSE() {
  _approvalSseRegistered = false;
}

/**
 * Extract the show title from a season media name.
 * "Big Mouth - Season 1" → "Big Mouth"
 * "The Strain - Season 3" → "The Strain"
 * Returns null if this isn't a season-format name.
 */
function extractShowTitle(mediaName: string): string | null {
  const match = mediaName.match(/^(.+?)\s+-\s+Season\s+\d+$/);
  return match && match[1] ? match[1] : null;
}

/** The ID of a season's show in its app. A season's ID is "<show ID>-s<number>". */
function showIdOf(item: ApprovalQueueItem): string | undefined {
  return item.externalId.match(/^(.+)-s\d+$/)?.[1];
}

export function useApprovalQueue() {
  const api = useApi();
  const { diskGroupModes } = useEngineControl();
  const { on: sseOn } = useEventStream();
  const { t } = useI18n();
  const { lastFetchOk, loadError, markSuccess, markFailure } = useFetchStatus();

  // State — shared across pages via useState
  const pendingItems = useState<ApprovalGroup[]>('approvalPending', () => []);
  const snoozedItems = useState<ApprovalGroup[]>('approvalSnoozed', () => []);
  const approvedItems = useState<ApprovalGroup[]>('approvalApproved', () => []);
  const loading = useState<Record<string, boolean>>('approvalLoading', () => ({}));

  const isApprovalMode = computed(() =>
    Object.values(diskGroupModes.value).includes(MODE_APPROVAL),
  );

  /** True when any queue (pending, snoozed, approved) contains items. */
  const hasQueueItems = computed(
    () =>
      pendingItems.value.length > 0 ||
      snoozedItems.value.length > 0 ||
      approvedItems.value.length > 0,
  );

  /**
   * Fetch all approval queue items and group them for display.
   * The approval_queue table IS the source of truth — no preview cross-referencing.
   *
   * Always fetches regardless of diskGroupModes because a disk group may
   * be in approval mode even when others are in dry-run.
   */
  async function fetchQueue() {
    try {
      // Fetch all approval queue items (all statuses)
      const allItems = (await api.GET('/approval-queue', { query: { limit: 1000 } })) ?? [];

      // Group items: seasons under their parent show, standalone items as-is
      const groupMap = new Map<
        string,
        {
          showTitle: string;
          type: string;
          items: ApprovalQueueItem[];
          isShowGroup: boolean;
        }
      >();

      for (const item of allItems) {
        const showTitle = extractShowTitle(item.mediaName);
        const showId = showIdOf(item);

        if (showTitle && showId && item.mediaType === 'season') {
          // Season entry — group under the show
          const key = `show-${item.integrationId}-${showId}`;
          const existing = groupMap.get(key);
          if (existing) {
            existing.items.push(item);
          } else {
            groupMap.set(key, {
              showTitle,
              type: 'show',
              items: [item],
              isShowGroup: true,
            });
          }
        } else {
          // Standalone item (movie, show without seasons, artist, book, etc.)
          groupMap.set(`item-${item.id}`, {
            showTitle: item.mediaName,
            type: item.mediaType,
            items: [item],
            isShowGroup: false,
          });
        }
      }

      // Convert groups to ApprovalGroup format and categorize by state
      const pending: ApprovalGroup[] = [];
      const snoozed: ApprovalGroup[] = [];
      const approved: ApprovalGroup[] = [];

      for (const [key, group] of groupMap) {
        const auditIds = group.items.map((i) => i.id);
        let totalSize = 0;
        let bestScore = 0;
        let bestScoreDetails = '';
        let hasAnySnoozed = false;
        let hasAllApproved = true;
        let groupSnoozedUntil: string | undefined;
        const now = new Date();

        const seasons: Array<ApprovalGroup['seasons'][number]> = [];

        for (const item of group.items) {
          totalSize += item.sizeBytes;
          const score = item.score ?? 0;
          if (score > bestScore) {
            bestScore = score;
            bestScoreDetails = item.scoreDetails;
          }

          seasons.push({
            title: item.mediaName,
            sizeBytes: item.sizeBytes,
            score,
            auditId: item.id,
            scoreDetails: item.scoreDetails,
            type: item.mediaType,
          });

          // Track group-level state
          if (item.status !== 'approved') hasAllApproved = false;
          if (
            item.status === 'rejected' &&
            item.snoozedUntil &&
            new Date(item.snoozedUntil) > now
          ) {
            hasAnySnoozed = true;
            groupSnoozedUntil = item.snoozedUntil;
          }
        }

        // Sort seasons by name with numeric awareness so
        // "Season 2" sorts before "Season 10"
        seasons.sort((a, b) => a.title.localeCompare(b.title, undefined, { numeric: true }));

        // Determine group state: snoozed wins over pending, approved only if ALL are approved
        let state: ApprovalGroup['state'] = 'pending';
        if (hasAnySnoozed) {
          state = 'snoozed';
        } else if (hasAllApproved && auditIds.length > 0) {
          state = 'approved';
        }

        // Use the first item's collectionGroup — all items in the group should share it
        const collectionGroup = group.items[0]?.collectionGroup || undefined;

        const approvalGroup: ApprovalGroup = {
          key,
          showTitle: group.showTitle,
          year: group.items[0]?.year,
          type: group.type,
          totalSizeBytes: totalSize,
          score: bestScore,
          seasonCount: group.isShowGroup ? group.items.length : 0,
          posterUrl: group.items[0]?.posterUrl || undefined,
          seasons,
          state,
          auditIds,
          integrationIds: [...new Set(group.items.map((i) => i.integrationId))],
          snoozedUntil: groupSnoozedUntil,
          scoreDetails: bestScoreDetails,
          collectionGroup,
        };

        if (state === 'approved') {
          approved.push(approvalGroup);
        } else if (state === 'snoozed') {
          snoozed.push(approvalGroup);
        } else {
          pending.push(approvalGroup);
        }
      }

      // Sort each list by score descending (highest-priority items first)
      const byScore = (a: ApprovalGroup, b: ApprovalGroup) => b.score - a.score;
      pendingItems.value = pending.sort(byScore);
      snoozedItems.value = snoozed.sort(byScore);
      approvedItems.value = approved.sort(byScore);
      markSuccess();
    } catch (e) {
      console.warn('[useApprovalQueue] fetchQueue failed:', e);
      markFailure();
    }
  }

  /** Approve all items in a group — calls POST /approval-queue/:id/approve for each ID */
  async function approveGroup(group: ApprovalGroup) {
    if (group.auditIds.length === 0) return;

    // Optimistic update: move from pending to approved
    pendingItems.value = pendingItems.value.filter((g) => g.key !== group.key);
    snoozedItems.value = snoozedItems.value.filter((g) => g.key !== group.key);
    approvedItems.value = [...approvedItems.value, { ...group, state: 'approved' }];

    try {
      await Promise.all(
        group.auditIds.map((id) => api.POST('/approval-queue/{id}/approve', { path: { id } })),
      );
      toast.success(t('approval.groupApprovedToast'));
    } catch (e: unknown) {
      // Revert optimistic update on failure
      approvedItems.value = approvedItems.value.filter((g) => g.key !== group.key);
      pendingItems.value = [...pendingItems.value, group];

      const fe = e as FetchError;
      if (fe?.statusCode === 409) {
        toast.error(fe.data?.error || t('approval.blockedToast'));
      } else {
        toast.error(t('approval.approveFailedToast'));
      }
    }
  }

  /** Reject (snooze) all items in a group — calls POST /approval-queue/:id/reject for each ID */
  async function rejectGroup(group: ApprovalGroup) {
    if (group.auditIds.length === 0) return;

    // Optimistic update: move from pending to snoozed
    pendingItems.value = pendingItems.value.filter((g) => g.key !== group.key);
    const snoozeExpiry = new Date(Date.now() + 24 * 60 * 60 * 1000).toISOString();
    snoozedItems.value = [
      ...snoozedItems.value,
      { ...group, state: 'snoozed', snoozedUntil: snoozeExpiry },
    ];

    try {
      await Promise.all(
        group.auditIds.map((id) => api.POST('/approval-queue/{id}/reject', { path: { id } })),
      );
      toast.info(t('approval.groupSnoozedToast'));
      // Background refresh to get accurate snooze duration from server
      fetchQueue();
    } catch {
      // Revert optimistic update on failure
      snoozedItems.value = snoozedItems.value.filter((g) => g.key !== group.key);
      pendingItems.value = [...pendingItems.value, group];
      toast.error(t('approval.snoozeFailedToast'));
    }
  }

  /** Undo snooze for all items in a group — calls POST /approval-queue/:id/unsnooze for each ID */
  async function unsnoozeGroup(group: ApprovalGroup) {
    if (group.auditIds.length === 0) return;

    // Optimistic update: move from snoozed to pending
    snoozedItems.value = snoozedItems.value.filter((g) => g.key !== group.key);
    pendingItems.value = [...pendingItems.value, { ...group, state: 'pending' }];

    try {
      await Promise.all(
        group.auditIds.map((id) => api.POST('/approval-queue/{id}/unsnooze', { path: { id } })),
      );
      toast.success(t('approval.unsnoozeSuccessToast'));
      // Background refresh to sync with server state
      fetchQueue();
    } catch {
      // Revert optimistic update on failure
      pendingItems.value = pendingItems.value.filter((g) => g.key !== group.key);
      snoozedItems.value = [...snoozedItems.value, group];
      toast.error(t('approval.unsnoozeFailedToast'));
    }
  }

  /** Approve a single season by its approval queue ID, then refresh the queue */
  async function approveSeason(auditId: number) {
    try {
      await api.POST('/approval-queue/{id}/approve', { path: { id: auditId } });
      toast.success(t('approval.seasonApprovedToast'));
      fetchQueue();
    } catch (e: unknown) {
      const fe = e as FetchError;
      if (fe?.statusCode === 409) {
        toast.error(fe.data?.error || t('approval.blockedToast'));
      } else {
        toast.error(t('approval.seasonApproveFailedToast'));
      }
    }
  }

  /** Snooze a single season by its approval queue ID, then refresh the queue */
  async function snoozeSeason(auditId: number) {
    try {
      await api.POST('/approval-queue/{id}/reject', { path: { id: auditId } });
      toast.info(t('approval.seasonSnoozedToast'));
      fetchQueue();
    } catch {
      toast.error(t('approval.seasonSnoozeFailedToast'));
    }
  }

  /** Dismiss all items in a group — calls DELETE /approval-queue/:id for each ID */
  async function dismissGroup(group: ApprovalGroup) {
    if (group.auditIds.length === 0) return;

    // Optimistic update: remove from both lists
    pendingItems.value = pendingItems.value.filter((g) => g.key !== group.key);
    snoozedItems.value = snoozedItems.value.filter((g) => g.key !== group.key);

    try {
      await Promise.all(
        group.auditIds.map((id) => api.DELETE('/approval-queue/{id}', { path: { id } })),
      );
      toast.info(t('approval.dismissedToast'));
    } catch {
      // Revert optimistic update on failure
      if (group.state === 'snoozed') {
        snoozedItems.value = [...snoozedItems.value, group];
      } else {
        pendingItems.value = [...pendingItems.value, group];
      }
      toast.error(t('approval.dismissFailedToast'));
    }
  }

  /** Dismiss a single season by its approval queue ID, then refresh the queue */
  async function dismissSeason(auditId: number) {
    try {
      await api.DELETE('/approval-queue/{id}', { path: { id: auditId } });
      toast.info(t('approval.seasonDismissedToast'));
      fetchQueue();
    } catch {
      toast.error(t('approval.seasonDismissFailedToast'));
    }
  }

  /** Clear the entire approval queue (pending + rejected items) */
  async function clearQueue() {
    // Optimistic update: clear pending and snoozed lists
    const prevPending = pendingItems.value;
    const prevSnoozed = snoozedItems.value;
    pendingItems.value = [];
    snoozedItems.value = [];

    try {
      await api.POST('/approval-queue/clear');
      toast.info(t('approval.clearedToast'));
    } catch {
      // Revert optimistic update on failure
      pendingItems.value = prevPending;
      snoozedItems.value = prevSnoozed;
      toast.error(t('approval.clearFailedToast'));
    }
  }

  // ---------------------------------------------------------------------------
  // SSE subscriptions — registered once globally to refresh queue on changes
  // ---------------------------------------------------------------------------
  if (import.meta.client && !_approvalSseRegistered) {
    _approvalSseRegistered = true;

    const refreshOnEvent = () => {
      fetchQueue();
    };

    // Queue state changes that warrant a refresh
    sseOn(EVENT_ENGINE_COMPLETE, refreshOnEvent);
    sseOn(EVENT_DELETION_SUCCESS, refreshOnEvent);
    sseOn(EVENT_DELETION_FAILED, refreshOnEvent);
    sseOn(EVENT_APPROVAL_APPROVED, refreshOnEvent);
    sseOn(EVENT_APPROVAL_REJECTED, refreshOnEvent);
    sseOn(EVENT_APPROVAL_ORPHANS_RECOVERED, refreshOnEvent);
    sseOn(EVENT_APPROVAL_BULK_UNSNOOZED, refreshOnEvent);
    sseOn(EVENT_APPROVAL_QUEUE_CLEARED, refreshOnEvent);
    sseOn(EVENT_APPROVAL_DISMISSED, refreshOnEvent);
    sseOn(EVENT_APPROVAL_RETURNED_TO_PENDING, refreshOnEvent);
  }

  if (import.meta.hot) {
    import.meta.hot.dispose(() => {
      _approvalSseRegistered = false;
    });
  }

  return {
    // State
    pendingItems: readonly(pendingItems),
    snoozedItems: readonly(snoozedItems),
    approvedItems: readonly(approvedItems),
    loading: readonly(loading),
    lastFetchOk,
    loadError,
    isApprovalMode,
    hasQueueItems,

    // Actions
    fetchQueue,
    approveGroup,
    rejectGroup,
    unsnoozeGroup,
    approveSeason,
    snoozeSeason,
    dismissGroup,
    dismissSeason,
    clearQueue,
  };
}
