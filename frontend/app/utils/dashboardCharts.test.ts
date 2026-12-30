import { describe, expect, it } from 'vitest';
import { slowRunLimits, usageAxis, usageLine } from './dashboardCharts';

describe('usageLine', () => {
  const at = (minute: number) => `2026-01-01T00:${String(minute).padStart(2, '0')}:00Z`;
  const disk = {
    diskGroupId: 1,
    points: [
      { timestamp: at(0), usedBytes: 90, totalBytes: 100 },
      { timestamp: at(10), usedBytes: 150, totalBytes: 200 },
    ],
  };

  it('puts cleanups on the closest point of their own disk', () => {
    const line = usageLine(disk, [
      { diskGroupId: 1, timestamp: at(1), deleted: 2, freedBytes: 10 },
      { diskGroupId: 1, timestamp: at(4), deleted: 1, freedBytes: 5 },
      { diskGroupId: 2, timestamp: at(9), deleted: 7, freedBytes: 70 },
    ]);
    expect(line.map((p) => [p.pct, p.deleted, p.freedBytes])).toEqual([
      [90, 3, 15],
      [75, 0, 0],
    ]);
  });

  it('skips measurements without a disk size', () => {
    const points = [{ timestamp: at(0), usedBytes: 0, totalBytes: 0 }];
    expect(usageLine({ diskGroupId: 1, points }, [])).toEqual([]);
  });
});

describe('usageAxis', () => {
  it('zooms in, but not on tiny changes', () => {
    expect(usageAxis([80, 80.1]).max - usageAxis([80, 80.1]).min).toBeCloseTo(5);
    expect(usageAxis([70, 90])).toEqual({ min: 67, max: 93 });
  });

  it('stays between 0 and 100', () => {
    expect(usageAxis([1, 99])).toEqual({ min: 0, max: 100 });
  });
});

describe('slowRunLimits', () => {
  it('compares with the typical run', () => {
    expect(slowRunLimits(5000)).toEqual({ slow: 10000, verySlow: 20000 });
  });

  it('ignores small differences between quick runs', () => {
    expect(slowRunLimits(20)).toEqual({ slow: 1020, verySlow: 3020 });
  });
});
