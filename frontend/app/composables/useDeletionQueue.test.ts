import { describe, it, expect, vi, beforeEach } from 'vitest';
import { ref, readonly, type Ref } from 'vue';
import { _resetDeletionQueueSSE, useDeletionQueue } from './useDeletionQueue';

const stateStore = new Map<string, Ref>();
function mockUseState<T>(key: string, init?: () => T): Ref<T> {
  if (!stateStore.has(key)) {
    stateStore.set(key, ref(init ? init() : undefined) as Ref);
  }
  return stateStore.get(key) as Ref<T>;
}

const mockApiFetch = vi.fn();
function mockUseApi() {
  return {
    GET: mockApiFetch,
    POST: mockApiFetch,
    PUT: mockApiFetch,
    PATCH: mockApiFetch,
    DELETE: mockApiFetch,
  };
}

function mockUseEventStream() {
  return {
    connected: readonly(ref(false)),
    reconnecting: readonly(ref(false)),
    lastEventId: readonly(ref('')),
    connect: vi.fn(),
    disconnect: vi.fn(),
    on: vi.fn(),
    off: vi.fn(),
  };
}

vi.stubGlobal('useState', mockUseState);
vi.stubGlobal('useApi', mockUseApi);
vi.stubGlobal('useEventStream', mockUseEventStream);
vi.stubGlobal('useI18n', () => ({ t: (key: string) => key }));
vi.stubGlobal('ref', ref);
vi.stubGlobal('readonly', readonly);

describe('useDeletionQueue cancel', () => {
  beforeEach(() => {
    stateStore.clear();
    mockApiFetch.mockReset();
    _resetDeletionQueueSSE();
  });

  const queued = (diskGroupId: number | undefined, integrationId: number, externalId: string) => ({
    mediaName: 'Serenity',
    mediaType: 'movie',
    sizeBytes: 1,
    score: 1,
    diskGroupId,
    integrationId,
    externalId,
  });
  const target = queued(1, 1, '42');
  // Same title and type as the target, but different items.
  const others = [queued(2, 1, '42'), queued(1, 2, '42'), queued(1, 1, '7')];

  it('cancels only the item with the same identity', async () => {
    mockUseState('deletionQueueItems', () => [target, ...others]);
    mockApiFetch.mockResolvedValue(undefined);
    const { cancelItem, queuedItems } = useDeletionQueue();
    await cancelItem(target);

    expect(mockApiFetch).toHaveBeenCalledWith('/deletion-queue', {
      query: { diskGroupId: 1, integrationId: 1, externalId: '42' },
    });
    expect(queuedItems.value).toEqual(others);
  });

  it('snoozes only the item with the same identity', async () => {
    mockUseState('deletionQueueItems', () => [target, ...others]);
    mockApiFetch.mockResolvedValue(undefined);
    const { snoozeItem, queuedItems } = useDeletionQueue();
    await snoozeItem(target);

    expect(mockApiFetch).toHaveBeenCalledWith('/deletion-queue/snooze', {
      body: { diskGroupId: 1, integrationId: 1, externalId: '42' },
    });
    expect(queuedItems.value).toEqual(others);
  });
});
