import { describe, it, expect, vi, beforeEach } from 'vitest';
import { ref, readonly, watch, type Ref } from 'vue';
import { useSunsetQueue } from './useSunsetQueue';

const { toastErrorSpy } = vi.hoisted(() => ({ toastErrorSpy: vi.fn() }));
vi.mock('vue-sonner', () => ({ toast: { success: vi.fn(), error: toastErrorSpy } }));

const api = { GET: vi.fn(), POST: vi.fn(), PATCH: vi.fn(), DELETE: vi.fn() };
const stateStore = new Map<string, Ref>();

vi.stubGlobal('useState', (key: string, init: () => unknown) => {
  if (!stateStore.has(key)) stateStore.set(key, ref(init()));
  return stateStore.get(key);
});
vi.stubGlobal('useApi', () => api);
vi.stubGlobal('useEventStream', () => ({ on: vi.fn() }));
vi.stubGlobal('useEngineControl', () => ({ runCompletionCounter: ref(0) }));
vi.stubGlobal('useI18n', () => ({ t: (key: string) => key }));
vi.stubGlobal('ref', ref);
vi.stubGlobal('readonly', readonly);
vi.stubGlobal('watch', watch);

describe('useSunsetQueue reschedule', () => {
  beforeEach(() => {
    vi.clearAllMocks();
    stateStore.clear();
    api.GET.mockResolvedValue([]);
  });

  it('says it is too late when the item is already being deleted', async () => {
    api.PATCH.mockRejectedValue(Object.assign(new Error('Conflict'), { statusCode: 409 }));
    await useSunsetQueue().rescheduleItem(1, '2027-01-28');

    expect(toastErrorSpy).toHaveBeenCalledWith('sunset.rescheduleTooLateToast');
    expect(api.GET).toHaveBeenCalledWith('/sunset-queue');
  });

  it('shows the general error for other failures', async () => {
    api.PATCH.mockRejectedValue(new Error('offline'));
    await useSunsetQueue().rescheduleItem(1, '2027-01-28');

    expect(toastErrorSpy).toHaveBeenCalledWith('sunset.rescheduleFailedToast');
  });
});
