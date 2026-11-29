const SHELL_CACHE = 'pock-drive-shell-v2';
const SHARE_CACHE = 'pock-drive-share-inbox-v1';

self.addEventListener('install', (event) => {
  event.waitUntil(
    caches.open(SHELL_CACHE).then((c) => c.addAll(['/', '/manifest.webmanifest', '/assets/pock-logo.svg', '/assets/pock-logo.png']).catch(() => {}))
  );
  self.skipWaiting();
});

self.addEventListener('activate', (event) => {
  event.waitUntil(
    caches.keys().then((keys) =>
      Promise.all(keys.filter((k) => k.startsWith('pock-drive-shell-') && k !== SHELL_CACHE).map((k) => caches.delete(k)))
    ).then(() => self.clients.claim())
  );
});

self.addEventListener('fetch', (event) => {
  const url = new URL(event.request.url);

  // Intercept Web Share Target POSTs from iOS/Android Share Sheets!
  if (event.request.method === 'POST' && url.pathname === '/share-target') {
    event.respondWith((async () => {
      try {
        const form = await event.request.formData();
        const files = form.getAll('files');
        const cache = await caches.open(SHARE_CACHE);
        const manifest = [];
        let idx = 0;
        for (const f of files) {
          if (f && typeof f.arrayBuffer === 'function') {
            const key = `/__share_inbox__/${Date.now()}-${idx++}-${encodeURIComponent(f.name || 'shared.bin')}`;
            await cache.put(key, new Response(f, {
              headers: {
                'Content-Type': f.type || 'application/octet-stream',
                'X-Pock-Filename': encodeURIComponent(f.name || 'shared.bin'),
              },
            }));
            manifest.push({ key, name: f.name || 'shared.bin', type: f.type || 'application/octet-stream', size: f.size || 0 });
          }
        }
        await cache.put('/__share_inbox__/manifest.json', new Response(JSON.stringify(manifest), {
          headers: { 'Content-Type': 'application/json' },
        }));
      } catch (e) {
        console.warn('Share target stash failed:', e);
      }
      return Response.redirect('/?shared=1', 303);
    })());
    return;
  }

  if (event.request.method !== 'GET') return;

  if (url.pathname.startsWith('/api/') || url.pathname.startsWith('/auth/') || url.pathname.startsWith('/_blob/')) {
    return;
  }

  if (url.pathname.startsWith('/assets/pock_app') || url.pathname.startsWith('/assets/perf-hud') || url.pathname.startsWith('/assets/p2p-bridge') || url.pathname.startsWith('/assets/passkey-bridge')) {
    event.respondWith(
      caches.open(SHELL_CACHE).then((cache) =>
        cache.match(event.request).then((hit) => hit || fetch(event.request).then((resp) => {
          if (resp.ok) cache.put(event.request, resp.clone());
          return resp;
        }))
      )
    );
    return;
  }

  if (event.request.mode === 'navigate' || url.pathname === '/' || url.pathname === '/manifest.webmanifest') {
    event.respondWith(
      fetch(event.request).then((resp) => {
        if (resp.ok) {
          const clone = resp.clone();
          caches.open(SHELL_CACHE).then((c) => c.put(event.request, clone));
        }
        return resp;
      }).catch(() => caches.match(event.request).then((r) => r || caches.match('/')))
    );
  }
});
