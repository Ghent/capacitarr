/** Calculations behind the dashboard charts. */
import type { CleanupPoint, DiskUsageHistory } from '~/types/api';

export interface UsagePoint {
  x: number;
  pct: number;
  usedBytes: number;
  totalBytes: number;
  deleted: number;
  freedBytes: number;
}

/** A disk's line. Each cleanup is added to the point closest in time, so its dot is on the line. */
export function usageLine(disk: DiskUsageHistory, cleanups: CleanupPoint[]): UsagePoint[] {
  const line = disk.points
    .filter((p) => p.totalBytes > 0)
    .map((p) => ({
      x: new Date(p.timestamp).getTime(),
      pct: (p.usedBytes / p.totalBytes) * 100,
      usedBytes: p.usedBytes,
      totalBytes: p.totalBytes,
      deleted: 0,
      freedBytes: 0,
    }));
  if (line.length === 0) return line;
  for (const cleanup of cleanups) {
    if (cleanup.diskGroupId !== disk.diskGroupId) continue;
    const x = new Date(cleanup.timestamp).getTime();
    const closest = line.reduce((a, b) => (Math.abs(b.x - x) < Math.abs(a.x - x) ? b : a));
    closest.deleted += cleanup.deleted;
    closest.freedBytes += cleanup.freedBytes;
  }
  return line;
}

/** Smallest range of the usage axis, in percentage points, so that tiny changes stay small. */
const MIN_USAGE_SPAN = 5;

/** The part of 0–100% that the lines move in, with some space around it. */
export function usageAxis(values: number[]): { min: number; max: number } {
  if (values.length === 0) return { min: 0, max: 100 };
  const low = Math.min(...values);
  const high = Math.max(...values);
  const span = Math.max((high - low) * 1.3, MIN_USAGE_SPAN);
  const middle = (low + high) / 2;
  return { min: Math.max(0, middle - span / 2), max: Math.min(100, middle + span / 2) };
}

/**
 * From which duration a run counts as slow or very slow. It has to take some seconds
 * longer too, or quick runs would stand out for no reason.
 */
export function slowRunLimits(typicalMs: number): { slow: number; verySlow: number } {
  return {
    slow: Math.max(typicalMs * 2, typicalMs + 1000),
    verySlow: Math.max(typicalMs * 4, typicalMs + 3000),
  };
}
