import type { DiskGroup } from '~/types/api';

/** The disks that have the same mount path as this one, including itself. */
export function disksAtPath(group: DiskGroup, groups: DiskGroup[]): DiskGroup[] {
  return groups.filter((g) => g.mountPath === group.mountPath);
}

/** Whether the path is not enough to tell this disk from another one. */
export function hasSeveralDisks(group: DiskGroup, groups: DiskGroup[]): boolean {
  return group.diskNumber > 1 || disksAtPath(group, groups).length > 1;
}

/** Whether there is something to choose: several apps or several disks at the path. */
export function canChooseDisks(group: DiskGroup, groups: DiskGroup[]): boolean {
  return (
    group.awaitingDiskChoice ||
    hasSeveralDisks(group, groups) ||
    (group.integrations?.length ?? 0) > 1 ||
    (group.undecided?.length ?? 0) > 0
  );
}
