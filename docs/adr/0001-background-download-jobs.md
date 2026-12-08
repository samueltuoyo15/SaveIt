# 0001. Downloads run as background jobs

- Status: Accepted
- Date: 2026-11-06

## Context

The first version held the HTTP request open while yt-dlp downloaded and
merged the whole file. Cloudflare drops requests that send no bytes for about
100 seconds, so long videos failed. Unbounded parallel downloads also got the
container OOM-killed.

## Decision

`internal/jobs` runs each download in the background:

1. `POST /api/download` starts (or reuses) a job and returns its ID.
2. The browser polls `GET /api/download/status` once a second.
3. When done, the browser fetches `GET /download/file`, served with
   `http.ServeContent` so it has `Content-Length` and Range support.

Jobs are deduplicated by `sha256(url + format)`, so repeat clicks and different
users share one download. A job is only cancelled when every waiting client has
left (`users` counter), and unpolled jobs are cancelled after `AbandonAfter`
(2 minutes).

## Consequences

- No proxy timeouts, real browser progress, resumable file downloads.
- Finished files live on local disk, so disk usage must be bounded (see 0004).
- Job state is in memory: a restart loses in-flight jobs. Acceptable for a free
  tool; users just click again.
