# 0003. Concurrency sized from container memory

- Status: Accepted
- Date: 2026-11-06

## Context

Each yt-dlp process plus the Deno helper it runs for YouTube peaks around
180 to 200 MB. Deno alone would grab about 335 MB per call if uncapped. On
Kubernetes-style hosts one OOM kill takes down the whole container, and the
user only sees "Our server is busy right now" (the frontend maps 502/503 to
that message), with no crash log.

## Decision

- `cmd/server/main.go` reads the cgroup memory limit and budgets about 200 MB
  per process, capped at 12. One third of slots go to info lookups, the rest to
  downloads. Override with `MAX_CONCURRENT_DOWNLOADS` / `MAX_CONCURRENT_INFO`.
- The Dockerfile caps Deno with
  `DENO_V8_FLAGS=--max-old-space-size=96,--max-semi-space-size=4`.
- `YTDLP_CONCURRENT_FRAGMENTS` defaults to 4. The old value (up to 64) gave each
  download dozens of threads and buffers and caused OOM kills.
- Concurrent `/api/info` calls for the same URL collapse into one yt-dlp
  process (`fetchInfoOnce`).

## Consequences

- Under heavy load users wait in a queue instead of crashing everyone.
- Give the container at least 512 MB. Below that, the server logs a warning.
