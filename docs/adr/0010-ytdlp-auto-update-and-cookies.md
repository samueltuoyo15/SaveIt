# 0010. yt-dlp auto-update, JS challenges, and PO tokens

- Status: Accepted (updated 2026-12-08)
- Date: 2026-11-06

## Context

YouTube changes its player often. Older yt-dlp versions start failing with
HTTP 403 within days, so a version pinned at build time is not enough. YouTube
also requires solving JavaScript player challenges (EJS) and Proof-of-Origin
(PO) tokens for web clients, and blocks anonymous datacenter IPs.

Testing cookie-based bypasses on datacenter IPs (with and without
`bgutil-ytdlp-pot-provider` and `--remote-components ejs:github`) showed two
limitations:
1. Logged-in YouTube sessions on test accounts were placed into YouTube's
   SABR-only experiment, causing yt-dlp to see "Only images are available for
   download" and fail with "Requested format is not available".
2. Anonymous requests with PO tokens still triggered "Sign in to confirm you're
   not a bot" on datacenter IPs.

## Decision

- The Dockerfile installs the latest yt-dlp at build time, and the server runs
  `yt-dlp -U` at startup and every 12 hours (`YTDLP_AUTO_UPDATE`, default on).
- The runtime image is based on `bgutil-ytdlp-pot-provider` (Deno flavor), which
  provides Deno for yt-dlp's JS challenges and a local PO token HTTP server
  supervised by `ytdlp.StartPOTServer()` on `127.0.0.1:4416`.
- `ytdlp.commonArgs()` passes `--remote-components ejs:github` so the standalone
  yt-dlp zipapp can fetch EJS challenge solver scripts when needed.
- No `--user-agent` override: yt-dlp picks the right one per YouTube client,
  and a stale fixed string looks like a bot.
- Production runs without `YTDLP_COOKIES_B64` (left unset to avoid SABR-only
  format stripping) and relies on `YTDLP_PROXY_URL` + `YTDLP_PROXY_DOWNLOADS=true`
  for YouTube alongside the local PO token server.
- Optional cookie support (`YTDLP_COOKIES_B64` / `YTDLP_COOKIES_FILE`) remains
  in `internal/ytdlp/cookies.go` if needed in the future.

## Consequences

- Fixes for YouTube breakage arrive without a redeploy (unless `YTDLP_AUTO_UPDATE=false`).
- Running `bgutil` alongside the static ISP proxy mints valid PO tokens to help
  prevent YouTube throttling on the proxy IP.
- Container memory should be at least 1.5 GB (with `DENO_V8_FLAGS` capped) to
  accommodate `bgutil`, Deno, and concurrent `yt-dlp` workers cleanly.
