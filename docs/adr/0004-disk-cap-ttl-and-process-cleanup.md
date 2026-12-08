# 0004. Disk cap, short TTL, process-group cleanup

- Status: Accepted
- Date: 2026-12-08

## Context

SaveIt was going down with "server busy" and no crash logs. Likely causes:

1. Finished files sat in `/tmp/saveit` for 30 minutes. On many hosts `/tmp` is
   RAM-backed or a small ephemeral disk, so a few big videos fill it.
2. `/api/info` killed yt-dlp on timeout but not its Deno child (about 150 MB),
   then immediately started a second yt-dlp through the proxy.
3. A Redis blip at startup called `log.Fatalf` and crash-looped the container.

## Decision

- Default `DOWNLOAD_TTL_MIN` is 10 minutes (was 30).
- New `DOWNLOAD_MAX_DISK_MB` (default 512). After each finished download and on
  every janitor tick, the oldest finished files are evicted until total size is
  under the cap. The file that just finished is never evicted.
- `utils.KillGroup` puts yt-dlp and gallery-dl in their own process group and
  kills the whole group on cancel, with a 5 second `WaitDelay`.
- Failed photo jobs also remove their `_gallery` / `_single` temp folders.
- Redis ping at startup has a 5 second timeout and only logs a warning.
  go-redis reconnects by itself; a cache miss just means a fresh lookup.

## Consequences

- Memory and disk stay bounded under bursts.
- A user who waits more than 10 minutes to click the finished download, or
  whose file was evicted under heavy load, gets "This download has expired" and
  must click again.
- Production env must not override `DOWNLOAD_TTL_MIN=30`, or the old behaviour
  comes back.
