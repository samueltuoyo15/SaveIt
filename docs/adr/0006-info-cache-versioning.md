# 0006. Info cache and versioned keys

- Status: Accepted
- Date: 2026-11-26

## Context

`/api/info` spawns yt-dlp, which is slow and may burn proxy traffic. Popular
links get pasted many times.

## Decision

- Successful `/api/info` responses are cached in Redis for 30 minutes under
  `info:vN:<url>`. Failures are never cached, so a retry gets a fresh attempt.
- The version (`vN`) is bumped whenever the response shape or format selection
  changes. Current version: `v6` (added photos).

## Consequences

- After a deploy that changes formats, forgetting to bump the version means
  users get stale results. This happened with the Twitter silent-video fix: the
  old `info:v5` entry kept serving silent formats until it was deleted by hand.
- Redis is shared with other apps (`bull:*` keys belong to another project).
  Never `FLUSHDB` it; delete `info:*` keys only.
