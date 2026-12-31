import type { DiskGroup, RecycleBin } from '~/types/api';

/** The recycle bins on any of the disks, one per app. */
export function allRecycleBins(groups: DiskGroup[]): RecycleBin[] {
  // An app is on several disks if it uses more than one.
  const byApp = new Map(
    groups.flatMap((g) => g.recycleBins ?? []).map((b) => [b.integrationId, b]),
  );
  return [...byApp.values()];
}

/** The recycle bins that items of these apps would be moved to. */
export function recycleBinsFor(
  integrationIds: (number | undefined)[],
  bins: RecycleBin[],
): RecycleBin[] {
  return bins.filter((b) => integrationIds.includes(b.integrationId));
}
