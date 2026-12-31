// Removes the service worker that Capacitarr 1.5 to 3.x installed for its PWA.
//
// Deleting the PWA did not remove that worker from browsers. It keeps showing its
// saved copy of the old UI until this file replaces it. Browsers check this URL for
// an update when they open the page, so the file must keep its name. Do not delete
// it: someone can upgrade from 3.x at any time. Nothing registers it, so browsers
// that never had the old worker do not load it.

self.addEventListener('install', () => {
  self.skipWaiting();
});

self.addEventListener('activate', (event) => {
  event.waitUntil(removeOldWorker());
});

async function removeOldWorker() {
  // Other apps on the same origin can have caches too. Workbox ends the names of its
  // caches with the scope of the worker, so this matches only Capacitarr's.
  const names = await caches.keys();
  const ours = names.filter(
    (name) => name.startsWith('workbox-') && name.endsWith(`-${self.registration.scope}`),
  );
  await Promise.all(ours.map((name) => caches.delete(name)));

  const pages = await self.clients.matchAll({ type: 'window' });
  await self.registration.unregister();

  // Reload open pages, which still show the old UI. Do not wait for them: the browser
  // can hold a page load until this worker is active, and that needs this to finish.
  for (const page of pages) {
    page.navigate(page.url).catch(() => {});
  }
}
