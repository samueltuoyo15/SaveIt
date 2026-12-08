# 0002. Proxy strategy and its cost

- Status: Accepted (updated 2026-12-08)
- Date: 2026-12-08

## Context

YouTube (and occasionally Instagram or TikTok) blocks datacenter IPs, returning
"Sign in to confirm you're not a bot" or HTTP 403. Our host's IPs are datacenter
IPs, so YouTube lookups and downloads fail without a residential or ISP proxy.

Per-GB rotating residential billing proved unpredictable for a free tool: a
single heavy YouTube hour consumed ~700 MB and exhausted the balance, while
large top-up minimums made per-GB plans impractical.

## Decision

- **Proxy configuration**: standardized on `YTDLP_PROXY_URL` (keeping
  `DATAIMPULSE_PROXY_URL` only as a backwards-compatible fallback in Go).
- **Proxy type**: use an unmetered (unlimited-bandwidth) dedicated Static
  Residential (ISP) IPv4 HTTP proxy instead of metered per-GB residential pools,
  keeping monthly cost fixed regardless of user download volume.
- **Info lookups (`/api/info`)**: try direct first with an 8 second budget,
  fall back to `YTDLP_PROXY_URL` only if direct fails (`ytdlp.FetchInfo`).
- **File downloads**: when `YTDLP_PROXY_DOWNLOADS=true`, YouTube URLs route
  through `YTDLP_PROXY_URL` immediately. All other platforms (TikTok, Instagram,
  Facebook, Twitter/X, LinkedIn, Twitch) try direct first and fall back to the
  proxy only if direct fails (`internal/jobs`).
- **gallery-dl**: tries direct first (8 second budget for lookups) and falls back
  to the configured proxy only if direct fails, for both lookup and download.

## Consequences

- Predictable flat monthly proxy spend with no per-GB overage risk on heavy
  YouTube downloads.
- Non-YouTube traffic uses zero proxy bandwidth whenever direct requests succeed.
- If the proxy expires or is removed, non-YouTube platforms continue working
  directly while YouTube fails until a proxy is configured again.
