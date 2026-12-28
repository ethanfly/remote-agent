const CACHE_NAME = 'remote-agent-v3';

self.addEventListener('push', event => {
  const { Title, URL: link } = event.data.json();
  const hash = new URL(link).hash;
  if (!/^#(task|approval)=[\w-]+$/.test(hash)) return;
  event.waitUntil(self.registration.showNotification(Title, {
    body: '登录 Remote Agent 查看详情', icon: '/icon.svg', data: hash, tag: hash + Title
  }));
});

self.addEventListener('notificationclick', event => {
  event.notification.close();
  event.waitUntil(self.clients.openWindow('/' + event.notification.data));
});

self.addEventListener('install', (event) => {
  self.skipWaiting();
  event.waitUntil(
    caches.open(CACHE_NAME).then((cache) => cache.addAll(['/', '/manifest.webmanifest', '/icon.svg'])).catch(() => {})
  );
});

self.addEventListener('activate', (event) => {
  event.waitUntil(
    caches.keys().then((keys) =>
      Promise.all(keys.filter((k) => k !== CACHE_NAME).map((k) => caches.delete(k)))
    )
  );
  self.clients.claim();
});

self.addEventListener('fetch', (event) => {
  const url = new URL(event.request.url);
  // Never intercept API calls, WebSockets, or SSE streams.
  if (url.pathname.startsWith('/api/') || url.pathname.startsWith('/ws/') || event.request.method !== 'GET') {
    return;
  }
  event.respondWith(
    fetch(event.request).catch(() => caches.match(event.request).then((res) => res || caches.match('/')))
  );
});
