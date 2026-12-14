# 0015. Clip downloads by time range

- Status: Accepted
- Date: 2026-12-14

## Context

Users mostly want a short segment of a long video for Shorts, Reels or a
message, not the whole file. yt-dlp can cut while downloading with
`--download-sections`, and ffmpeg is already in the image for merging. The
naive version, adding the flag to a normal download, breaks two things: the
job key is `url+format`, so one user's 30 second cut would be served to the
next user who asked for the full video, and the UI has no idea how long a
video is, so it cannot check a requested range.

## Decision

- Add `jobs.Clip{Start, End}` in seconds. `Start` defaults to 0 and `End` is
  required, so a clip always has an end. `Validate` rejects negative values,
  an end that is not after the start, and ranges longer than 24 hours, with
  user-facing messages the handler returns as 400.
- The job key hashes the url, format and clip range. Jobs without a clip keep
  the original `url+format` hash, so full downloads still dedupe exactly as
  before. Two clips of the same video are separate jobs even when the format
  matches.
- Replace the positional `ytdlp.DownloadArgs(url, format, template, proxy)`
  with `DownloadArgs(DownloadOpts{URL, FormatID, OutTemplate, Section,
  UseProxy})`. `Section` becomes `--download-sections "*<start>-<end>"` when
  set. A clip is not applied to caption or photo jobs; the handler rejects
  those combinations with "Clips are only available for video and audio."
- Do not add `--force-keyframes-at-cuts`. Cutting stays a stream copy, so it
  is fast and cheap, at the cost of exact boundaries: the cut lands on the
  nearest keyframe, which can be a few seconds off for some sites.
- Expose `duration` (seconds, rounded) on `VideoInfo` so the UI can check the
  range and show the length. Bump the info cache key to `info:v8:` (ADR 0006).
- Finished clips download as `<title> (clip 30s-1m15s).<ext>` so several cuts
  of one video do not collide in the browser's downloads folder.
- UI: a "Clip to a time range" checkbox under the format picker, visible for
  video and audio tabs only, with two inputs that accept `90`, `1:30` or
  `1:02:05`. Invalid ranges show an inline message and do not start a job.

## Consequences

- Short clips of fragmented (DASH/HLS) media fetch only the needed fragments,
  which cuts bandwidth on long videos. Plain progressive files are still cut
  by ffmpeg after the ranged fetch.
- Clip start and end can be off by up to a keyframe interval. That is fine for
  social clips; users who need frame accuracy must trim the file locally.
- The Telegram bot still calls `Manager.Start` and cannot request a clip yet.
  Adding it means an extra input step and a callback field; that is a follow-up.
- Duration is for display and validation only. The server accepts an end past
  the video's length and yt-dlp stops at the end of the media.
