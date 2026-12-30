import { describe, expect, it } from 'vitest';
import type { DiskGroup } from '~/types/api';
import { canChooseDisks, hasSeveralDisks } from './diskChoice';

const radarr = { id: 1, name: 'Radarr', type: 'radarr' };
const sonarr = { id: 2, name: 'Sonarr', type: 'sonarr' };

function disk(fields: Partial<DiskGroup>): DiskGroup {
  return {
    id: 1,
    mountPath: '/media',
    diskNumber: 1,
    integrations: [radarr],
    ...fields,
  } as DiskGroup;
}

describe('diskChoice', () => {
  it('offers nothing for a disk with one app', () => {
    const groups = [disk({}), disk({ id: 2, mountPath: '/tv', integrations: [sonarr] })];
    expect(hasSeveralDisks(groups[0]!, groups)).toBe(false);
    expect(canChooseDisks(groups[0]!, groups)).toBe(false);
  });

  it('offers a choice for apps that share a path', () => {
    const shared = disk({ integrations: [radarr, sonarr] });
    expect(hasSeveralDisks(shared, [shared])).toBe(false);
    expect(canChooseDisks(shared, [shared])).toBe(true);
  });

  it('numbers both disks at a path', () => {
    const groups = [disk({}), disk({ id: 2, diskNumber: 2, integrations: [sonarr] })];
    expect(groups.map((g) => hasSeveralDisks(g, groups))).toEqual([true, true]);
    expect(canChooseDisks(groups[0]!, groups)).toBe(true);
  });

  it('offers a choice while a disk is paused or an app has none', () => {
    const paused = disk({ awaitingDiskChoice: true });
    const undecided = disk({ undecided: [sonarr] });
    expect(canChooseDisks(paused, [paused])).toBe(true);
    expect(canChooseDisks(undecided, [undecided])).toBe(true);
  });
});
