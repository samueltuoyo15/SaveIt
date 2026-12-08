# 0002. Proxy strategy and its cost

- Status: Accepted
- Date: 2026-12-08

## Context

YouTube (and sometimes Instagram) blocks datacenter IPs, returning "Sign in to
confirm you're not a bot" or HTTP 403. Our host's IPs are datacenter IPs, so
YouTube lookups and downloads failed without a residential proxy.

We use DataImpulse residential proxies, which bill per GB of traffic.

## Decision

- **Info lookups (`/api/info`)**: try direct first with an 8 second budget,
  fall back to the proxy only if direct fails (`ytdlp.FetchInfo`). Lookups are
  small JSON, so this costs very little.
- **File downloads**: when `YTDLP_PROXY_DOWNLOADS=true`, YouTube URLs go
  straight through the proxy (since datacenter IPs are blocked on YouTube).
  All other platforms (TikTok, Instagram, Facebook, Twitter/X, etc.) try direct
  first and fall back to the proxy only if direct fails (`internal/jobs`).
- **gallery-dl**: tries direct first (8 second budget for lookups) and falls back
  to the configured proxy only if direct fails, for both lookup and download.
- Proxy URL comes from `DATAIMPULSE_PROXY_URL`, falling back to
  `YTDLP_PROXY_URL`.

## Consequences

- On 2026-12-08 DataImpulse warned the balance had about 1 day left. With
  `YTDLP_PROXY_DOWNLOADS=true`, every video file (often hundreds of MB, for
  every platform, not just YouTube) goes through the paid proxy. That is where
  almost all the spend comes from.
- If the proxy balance runs out, YouTube breaks first. Other platforms
  (TikTok, Twitter, Facebook, Instagram) mostly work direct.
- Set up auto-recharge or a spend alert on DataImpulse.

## Follow-ups worth doing

- Proxy downloads only for hosts that need it (YouTube) instead of all hosts.
  This would cut proxy traffic by the share of non-YouTube downloads.
- Track bytes downloaded per platform so the bill is predictable.
