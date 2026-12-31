import { describe, expect, it } from 'vitest';
import type { DiskGroup, RecycleBin } from '~/types/api';
import { allRecycleBins, recycleBinsFor } from './recycleBin';

const radarr: RecycleBin = { integrationId: 1, name: 'Radarr', unknown: false };
const sonarr: RecycleBin = { integrationId: 2, name: 'Sonarr', unknown: true };

describe('allRecycleBins', () => {
  it('lists an app once, although it is on several disks', () => {
    const groups = [{ recycleBins: [radarr] }, {}, { recycleBins: [radarr, sonarr] }];
    expect(allRecycleBins(groups as DiskGroup[])).toEqual([radarr, sonarr]);
  });
});

describe('recycleBinsFor', () => {
  it('only returns the bins of the given apps', () => {
    expect(recycleBinsFor([2, 2, 3, undefined], [radarr, sonarr])).toEqual([sonarr]);
    expect(recycleBinsFor([], [radarr])).toEqual([]);
  });
});
