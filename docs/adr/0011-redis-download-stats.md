# 0011. Lightweight Redis download stats

- Status: Accepted
- Date: 2026-12-08

## Context

We wanted visibility into how many videos, audios, and photos SaveIt has
helped people download, plus which platforms drive the most traffic and bytes,
without adding another database or storing user PII (IPs, URLs, or titles).

## Decision

- When a download job finishes (`jobs.Config.OnComplete`), SaveIt asynchronously
  increments aggregate Redis hashes under `saveit:stats:*`:
  - `saveit:stats:totals` (`downloads`, `bytes`)
  - `saveit:stats:platforms` (count per platform)
  - `saveit:stats:platform_bytes` (bytes per platform)
  - `saveit:stats:kinds` (`video`, `audio`, `photos`)
  - `saveit:stats:daily` (count per UTC date `YYYY-MM-DD`)
- `GET /api/stats` returns the JSON summary when `STATS_TOKEN` is set in the
  environment:
  - `GET https://saveit.pxxl.pro/api/stats?token=<STATS_TOKEN>`
  - or `Authorization: Bearer <STATS_TOKEN>`
- If `STATS_TOKEN` is unset, `/api/stats` returns `404` (fail-closed).
- Redis write errors are ignored with a 2 second timeout so stats never block
  or fail a download.

## Consequences

- Instant usage and platform breakdown with zero extra infrastructure.
- Stats live in the shared Redis instance; never run `FLUSHDB` (see 0006).
