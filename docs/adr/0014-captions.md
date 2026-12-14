# 0014. Captions as first-class downloads

- Status: Accepted
- Date: 2026-12-14

## Context

yt-dlp returns every human-written and auto-generated caption track for a video
(`subtitles` and `automatic_captions` in its JSON), but SaveIt discarded them
and only offered media formats. Users ask for SRT files for accessibility,
note-taking, translation and republishing, and the data is already in the
metadata request we make for every link.

## Decision

- Parse both caption maps in `formats.ParseInfo` and expose them as
  `subtitles[]` on `/api/info`: `{lang, label, format_id, auto?}`.
- Use the existing job manager for caption downloads. A `format_id` of
  `subs-<lang>` (human) or `subs-auto-<lang>` (auto) routes the job to a
  yt-dlp run with `--skip-download`, `--sub-langs <lang>`, `--sub-format
  "srt/vtt/best"` and `--convert-subs srt`. Dedupe, TTL, disk cap, cancel and
  Range serving therefore work unchanged.
- Human tracks win. Auto captions are only offered when a video has no human
  ones, only for the original language plus a short common-language list, and
  the list is capped at 5. YouTube publishes 160+ auto tracks, and listing all
  of them would bury the real choices. Human tracks are capped at 12, ordered
  original language, then English, then alphabetically.
- Skip non-caption tracks that yt-dlp lists as subtitles, such as
  `live_chat` and `danmaku`.
- Validate the language against `^[A-Za-z][A-Za-z0-9_-]{0,31}$` before it is
  passed to `--sub-langs`, so a crafted format id cannot become another flag.
- Fetch captions direct first and retry through the proxy when configured:
  the request is about 30 KB, so it fits the metadata side of ADR 0002.
- Serve `.srt` as `application/x-subrip` and name the file
  `<title>.<lang>.srt`, so several tracks from one video do not collide in the
  browser's downloads folder.
- Bump the info cache key to `info:v7:` because the response shape changed
  (ADR 0006).

## Consequences

- The UI gains a fourth tab, Captions, and the Telegram bot and API clients can
  download captions with the same start/poll/fetch flow as media.
- Caption conversion needs ffmpeg, which the image already ships for merging.
- A missing track fails the job with "no captions were available for this
  video" instead of silently serving a different language.
- Caption jobs count as `captions` in the Redis download stats rather than
  inflating video numbers.
- Auto-generated tracks are deliberately incomplete. Extending the fallback
  list is a one-line change in `autoSubtitleLangs`, not a schema change.
