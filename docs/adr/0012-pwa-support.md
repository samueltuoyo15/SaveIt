# 0012. Progressive Web App (PWA) support

- Status: Accepted
- Date: 2026-12-08

## Context

Users frequently open SaveIt on mobile and desktop browsers to quickly paste
links. Making SaveIt installable as a PWA lets users launch it in a standalone
app window from their home screen or desktop without adding native app overhead.

## Decision

- Serve `public/manifest.webmanifest` at `/manifest.webmanifest` with
  `Content-Type: application/manifest+json`, `display: "standalone"`,
  `theme_color: "#000000"`, and square `192x192`, `512x512`, and `512x512`
  maskable PNG icons in `public/icons/`.
- Serve `public/sw.js` at root scope `/sw.js` with `Cache-Control: no-cache`
  so the service worker controls `/`.
- Keep `/sw.js` strictly limited to caching static shell assets (`/static/*` and
  `/public/icons/*`). It explicitly ignores `/api/*` and `/download/*` so live
  info lookups, job polling, and media file downloads are never intercepted or
  cached by the service worker.
- Capture `beforeinstallprompt` in `templates/index.html` and reveal a flat
  **Install App** button (`#pwaInstallBtn`) in the header when installable,
  hiding it automatically once running in standalone mode or after install.

## Consequences

- Browsers (Chrome, Edge, Android) recognize SaveIt as installable and surface
  both the native address-bar install prompt and the in-app Install button.
- iOS Safari supports Add to Home Screen with proper title, icon, and dark
  status bar styling.
- Media downloads and API requests bypass the service worker completely,
  avoiding stale cache or streaming bugs.
