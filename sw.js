// Port data is only useful live, so nothing is cached. This just explains a failed launch.
const page = `<!doctype html><html lang="en"><meta name="viewport" content="width=device-width"><title>nextport</title>
<style>:root{color-scheme:light dark}body{font:17px/1.5 system-ui,sans-serif;max-width:26em;margin:20vh auto;padding:0 20px}a{color:inherit}</style>
<h1>Can't reach nextport</h1><p>Check your connection and that the container is running.</p><p><a href="/">Try again</a></p></html>`;
self.addEventListener('install', () => self.skipWaiting());
self.addEventListener('activate', e => e.waitUntil(self.clients.claim()));
self.addEventListener('fetch', e => {
  if (e.request.mode === 'navigate' && e.request.method === 'GET')
    e.respondWith(fetch(e.request).catch(() => new Response(page, {status: 503, headers: {'Content-Type': 'text/html; charset=utf-8'}})));
});
