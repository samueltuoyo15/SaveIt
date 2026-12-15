# 0016. Clip-to-GIF export

- Status: Accepted
- Date: 2026-12-14

## Context

Users often clip a short 3 to 15 second moment from a video specifically to
share it as a looping GIF in chat apps, docs, or social posts. SaveIt already
cuts time ranges with yt-dlp (ADR 0015) and ships ffmpeg in the container image,
so encoding a short clip to GIF needs no new dependencies. Without clear bounds,
however, GIF encoding on a long or high-resolution clip can consume excessive
CPU, RAM, and disk space.

## Decision

- Extend `jobs.Clip` with `GIF bool` (sent as `gif: true` on
  `POST /api/download`) and cap GIF clips at `MaxGIFSeconds = 15`. `Validate`
  rejects GIF requests without a time range or longer than 15 seconds with
  user-facing messages returned as HTTP 400.
- Reject `gif: true` on audio-only, caption, and photo formats in
  `StartDownload` with "GIF export is only available for video formats."
- Include `gif` in `jobKey` so a GIF clip and an MP4 clip of the same
  `(url, format, start, end)` never collide in the job cache.
- When `Clip.GIF` is true, strip any `+audio` suffix from `format_id` before
  calling yt-dlp (`298+140` -> `298`). GIFs have no audio, so skipping the
  separate audio track avoids unnecessary downloads and DASH audio/video muxing
  failures during `--download-sections`.
- After yt-dlp finishes the clipped video download, `Manager.convertToGIF`
  sets the job phase to `"converting"` and runs ffmpeg with process-group
  cleanup (`killGroup`, ADR 0004) using a single-command two-pass palette
  filter: 12 fps, 480px width (aspect preserved, Lanczos scaling),
  `palettegen=stats_mode=diff`, and `paletteuse=dither=bayer:bayer_scale=3`
  with `-loop 0`.
- Remove the intermediate video file immediately after the `.gif` is written so
  GIF jobs do not double disk usage. `Job.File` names the output
  `<title> (clip 5s-15s).gif` and `DownloadFile` serves `.gif` as `image/gif`.
- UI: show a "Save as GIF (max 15s)" checkbox inside the clip controls on the
  Video tab only, with live 15 second validation and `"Converting your clip to
  a GIF."` progress copy.
- Telegram bot: once a chat sets a clip range up to 15 seconds on a video
  offer, show a one-tap "Save as GIF" button (`g:<key>`) that selects the
  smallest video format at least 480p, sets `Clip.GIF = true`, and uploads the
  resulting `.gif` via `sendAnimation` so it loops inline in the chat.

## Consequences

- Short video clips can be exported directly as crisp, compact looping GIFs
  with zero new dependencies and bounded CPU, memory, and disk usage.
- GIF output is fixed at 480px wide and 12 fps rather than user-configurable,
  keeping the UI minimal and file sizes shareable.
- If another PR claims ADR number 0016 before merge, this file can be
  renumbered to 0017 without code changes.
