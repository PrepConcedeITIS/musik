// Service worker for musik. Two jobs:
//  1. make the web version installable as a mobile app (Chrome/Android and
//     friends require a fetch handler for the install prompt);
//  2. keep the app shell usable when the server is briefly unreachable.
//
// Only static assets are cached. Everything under /api/ and the audio stream
// is left alone: the player must always talk to the live server.
const CACHE = "musik-shell-v1";

// Precached app shell. The edition pages are fetched per UI cookie, so only
// the shared pieces are listed here; navigations cache themselves on use.
const SHELL = [
  "/app.js",
  "/style.css",
  "/fonts.css",
  "/manifest.webmanifest",
  "/icons/icon-192.png",
  "/icons/icon-512.png",
];

const STATIC_EXT = /\.(js|css|woff2|png|svg|webmanifest)$/i;

self.addEventListener("install", (event) => {
  event.waitUntil(
    caches
      .open(CACHE)
      .then((cache) => cache.addAll(SHELL))
      .catch(() => {})
      .then(() => self.skipWaiting())
  );
});

self.addEventListener("activate", (event) => {
  event.waitUntil(
    caches
      .keys()
      .then((keys) => Promise.all(keys.filter((k) => k !== CACHE).map((k) => caches.delete(k))))
      .then(() => self.clients.claim())
  );
});

self.addEventListener("fetch", (event) => {
  const req = event.request;
  if (req.method !== "GET") return;
  const url = new URL(req.url);
  if (url.origin !== self.location.origin) return;
  // API, health and streams stay live.
  if (url.pathname.startsWith("/api/")) return;

  if (req.mode === "navigate") {
    // Network first so a deploy lands on the next load; the cache is only
    // the offline fallback for the app shell.
    event.respondWith(
      fetch(req)
        .then((res) => {
          const copy = res.clone();
          caches
            .open(CACHE)
            .then((cache) => cache.put("/", copy))
            .catch(() => {});
          return res;
        })
        .catch(() => caches.match("/").then((hit) => hit || Response.error()))
    );
    return;
  }

  if (!STATIC_EXT.test(url.pathname)) return;

  // Stale-while-revalidate for static assets: instant from cache, refreshed
  // in the background. app.js updates reach users through the app's own
  // version check (checkStaticVersion -> reload), not through this cache.
  event.respondWith(
    caches.match(req).then((cached) => {
      const network = fetch(req)
        .then((res) => {
          if (res.ok) {
            const copy = res.clone();
            caches
              .open(CACHE)
              .then((cache) => cache.put(req, copy))
              .catch(() => {});
          }
          return res;
        })
        .catch(() => cached);
      return cached || network;
    })
  );
});
