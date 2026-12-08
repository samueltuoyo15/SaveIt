# 0010. yt-dlp auto-update and YouTube cookies

- Status: Accepted
- Date: 2026-11-06

## Context

YouTube changes its player often. Older yt-dlp versions start failing with
HTTP 403 within days, so a version pinned at build time is not enough.
YouTube also asks datacenter IPs to "Sign in to confirm you're not a bot".

Routing YouTube video downloads through residential proxies (DataImpulse)
became too expensive for a side project: YouTube accounted for 73.7% of total
proxy bandwidth (1.08 GB out of 1.43 GB in one week), and DataImpulse enforces
a $50 minimum top-up after the initial $5 intro pack. Using throwaway YouTube
cookies lets YouTube downloads run directly without paying per GB of video
bytes.

## Decision

- The Dockerfile installs the latest yt-dlp at build time, and the server runs
  `yt-dlp -U` at startup and every 12 hours (`YTDLP_AUTO_UPDATE`, default on).
- Deno is installed because yt-dlp needs a JS runtime for YouTube's player
  challenges. Without it YouTube returns 403s or hides formats.
- No `--user-agent` override: yt-dlp picks the right one per YouTube client,
  and a stale fixed string looks like a bot.
- Optional cookies from a throwaway account via `YTDLP_COOKIES_B64` (base64 of
  cookies.txt) or `YTDLP_COOKIES_FILE`. They are copied to a private writable
  file because yt-dlp rewrites cookies.
- Always export cookies from a fresh Incognito/Private window (log into the
  throwaway account, visit `youtube.com/robots.txt`, export Netscape
  `cookies.txt`, then close the window without logging out). Switching accounts
  in a normal browser profile rotates cookies and leaks your main Gmail session
  into the export.

## Consequences

- Fixes for YouTube breakage arrive without a redeploy.
- An upstream yt-dlp regression also arrives without a redeploy. If downloads
  suddenly break everywhere, set `YTDLP_AUTO_UPDATE=false` and redeploy to pin
  the build-time version.
- Cuts residential proxy spend dramatically by keeping heavy YouTube media
  downloads direct (`YTDLP_PROXY_DOWNLOADS=false`).
- Throwaway cookies can eventually expire or get rate-limited; if YouTube
  starts failing again, re-export fresh cookies from an Incognito window or
  temporarily re-enable `YTDLP_PROXY_DOWNLOADS=true`.
