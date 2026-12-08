# 0009. Monitoring with Pxxl only, no status page

- Status: Accepted
- Date: 2026-12-08

## Context

SaveIt went down without anyone noticing until users said so. Options were a
third-party monitor (Better Stack, UptimeRobot), a public status page, or the
tools already built into Pxxl Plus.

## Decision

- `GET /health` returns `200 {"status":"ok"}`, is never cached and is not
  written to the request log.
- Pxxl **Uptime** checks `https://saveit.pxxl.pro/health` every minute,
  expecting 200. Two failures in a row send an email (and webhooks).
- Pxxl **Health check** uses the same path so a hung container is restarted.
- Pxxl **Usage alerts** warn before memory or disk run out.
- No public status page. Users of a free downloader do not check one; they
  just paste the link again.

## Consequences

- Zero extra services or cost.
- `/health` only proves the Go process answers. It does not check Redis,
  yt-dlp or the proxy balance. A dead proxy shows up as YouTube failures, not
  as downtime.
- If Pxxl itself goes down, nothing alerts. Accepted.
