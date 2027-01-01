/**
 * Shared show/season grouping logic for preview data.
 * Used by both rules.vue (deletion preview table) and useApprovalQueue.ts (approval queue).
 */
import type { EvaluatedItem } from '~/types/api';
import { showKeyOf } from './showKey';

export interface PreviewGroup {
  key: string;
  entry: EvaluatedItem;
  seasons: EvaluatedItem[];
}

/**
 * Group evaluated items by show, attaching seasons under their parent show.
 * Non-show/season items (movies, artists, books) are standalone groups.
 *
 * Two-pass approach:
 *   Pass 1: collect show entries and create groups for them.
 *   Pass 2: attach seasons to their parent show, or create synthetic groups for orphan seasons.
 *   Filter: remove show-level entries with no seasons when season items exist
 *     (nothing actionable). When no seasons are present (ShowLevelOnly mode),
 *     show entries are kept as standalone actionable items.
 */
export function groupEvaluatedItems(items: EvaluatedItem[]): PreviewGroup[] {
  const groups: PreviewGroup[] = [];
  // Map from show key → index in groups array
  const showMap = new Map<string, number>();

  // Pass 1: identify all show entries and create groups for them
  for (const item of items) {
    if (item.item?.type === 'show') {
      const showKey = showKeyOf(item.item);
      showMap.set(showKey, groups.length);
      groups.push({ key: `preview-show-${showKey}`, entry: item, seasons: [] });
    }
  }

  // Pass 2: attach seasons to their parent show, or create a synthetic show group
  for (const item of items) {
    const title = item.item?.title ?? '';
    if (item.item?.type === 'season' && title.includes(' - Season ')) {
      const showName = title.split(' - Season ')[0]!;
      const showKey = showKeyOf(item.item);
      const groupIdx = showMap.get(showKey);
      if (groupIdx !== undefined && groups[groupIdx]) {
        groups[groupIdx]!.seasons.push(item);
      } else {
        // Season without a parent show entry — create a synthetic group using the season as the parent
        showMap.set(showKey, groups.length);
        // Use the first season as the group entry but display the show name
        const syntheticEntry: EvaluatedItem = {
          ...item,
          item: { ...item.item, title: showName, type: 'show' },
        };
        groups.push({
          key: `preview-show-${showKey}-synthetic`,
          entry: syntheticEntry,
          seasons: [item],
        });
      }
    } else if (item.item?.type !== 'show') {
      // Non-show, non-season items (movies, artists, books, etc.)
      const key = `preview-${item.item?.integrationId}:${item.item?.externalId}`;
      groups.push({ key, entry: item, seasons: [] });
    }
    // Shows already handled in pass 1
  }

  // Filter out show-level entries with no seasons — they're only useful as
  // grouping parents. However, when ShowLevelOnly is enabled the backend drops
  // all season items and show-level entries ARE the actionable items, so we
  // must keep them. Detecting this is simple: if no season items exist in the
  // input, every show group is a standalone actionable entry.
  const hasSeasons = items.some((i) => i.item?.type === 'season');
  const filtered = groups.filter(
    (g) => !(hasSeasons && g.entry.item?.type === 'show' && g.seasons.length === 0),
  );

  // Re-sort by score descending. The two-pass grouping above destroys the
  // backend's score order because Pass 1 collects all shows before Pass 2
  // appends movies. Without this sort, items appear grouped by type instead
  // of by deletion priority.
  filtered.sort((a, b) => (b.entry.score ?? 0) - (a.entry.score ?? 0));

  return filtered.map((g) => {
    if (g.seasons.length <= 1) return g;
    // Sort seasons by title with numeric awareness so
    // "Season 2" sorts before "Season 10"
    return {
      ...g,
      seasons: [...g.seasons].sort((a, b) =>
        (a.item?.title ?? '').localeCompare(b.item?.title ?? '', undefined, { numeric: true }),
      ),
    };
  });
}
