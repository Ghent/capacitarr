// @vitest-environment node
import { readFileSync } from 'node:fs';
import { fileURLToPath } from 'node:url';
import { runInNewContext } from 'node:vm';
import { describe, expect, it, vi } from 'vitest';

const SCOPE = 'https://example.com/capacitarr/';

/** Runs public/sw.js with a fake browser, up to the end of its activate event. */
async function activateWorker(cacheNames: string[]) {
  const listeners: Record<string, (event: unknown) => void> = {};
  const page = { url: `${SCOPE}rules`, navigate: vi.fn(() => Promise.resolve(null)) };
  const caches = {
    keys: () => Promise.resolve(cacheNames),
    delete: vi.fn((_name: string) => Promise.resolve(true)),
  };
  const self = {
    addEventListener: (type: string, listener: (event: unknown) => void) => {
      listeners[type] = listener;
    },
    skipWaiting: vi.fn(),
    registration: { scope: SCOPE, unregister: vi.fn(() => Promise.resolve(true)) },
    clients: { matchAll: () => Promise.resolve([page]) },
  };

  const file = fileURLToPath(new URL('../public/sw.js', import.meta.url));
  runInNewContext(readFileSync(file, 'utf8'), { self, caches });

  listeners.install!({});
  let done: Promise<unknown> | undefined;
  listeners.activate!({ waitUntil: (promise: Promise<unknown>) => (done = promise) });
  await done;

  return { self, caches, page };
}

describe('sw.js', () => {
  it('replaces the old worker, unregisters itself, and reloads open pages', async () => {
    const { self, page } = await activateWorker([]);

    expect(self.skipWaiting).toHaveBeenCalled();
    expect(self.registration.unregister).toHaveBeenCalled();
    expect(page.navigate).toHaveBeenCalledWith(page.url);
  });

  // Caches belong to the whole origin, which a subdirectory install shares with other apps.
  it("deletes Capacitarr's caches but not those of other apps", async () => {
    const { caches } = await activateWorker([
      `workbox-precache-v2-${SCOPE}`,
      'workbox-precache-v2-https://example.com/',
      'workbox-precache-v2-https://example.com/other/',
      'other-app-data',
    ]);

    expect(caches.delete.mock.calls).toEqual([[`workbox-precache-v2-${SCOPE}`]]);
  });
});
