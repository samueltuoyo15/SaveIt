# 0005. Format selection rules

- Status: Accepted
- Date: 2026-11-26

## Context

yt-dlp returns dozens of formats per video. Showing them all confuses users,
and some choices produce files that will not play on phones or have no sound.

## Decision

`internal/formats.ParseInfo` keeps **one option per resolution**:

1. Plain files beat HLS/DASH streams (`isStream`). Streams have no known size
   and often no audio.
2. Then H.264 beats VP9, which beats AV1 (`codecRank`). AV1 lacks hardware
   decoding on many phones.
3. Then higher bitrate wins.
4. A combined (video+audio) format is never replaced by a video-only one when
   there is no separate audio to merge with.

Video-only picks are merged with the best audio (`video+audio`, output mp4).
YouTube "DRC" audio tracks (`-drc`) are skipped. Audio-only options are
capped at two.

**Twitter/X null codecs**: Twitter's direct MP4s report `vcodec` and `acodec`
as `null`, even though they contain both. We treat a format with dimensions
and an unset codec as video, and a non-stream file with dimensions and an
unset audio codec as having audio. Before this fix, Twitter downloads picked
the silent HLS track (user report on 2026-11-26).

## Consequences

- Clean UI with plain names (Full HD, HD, Best sound).
- Any change here must bump the info cache version (see 0006), or users keep
  getting the old, possibly silent, options for 30 minutes.
- Covered by `TestParseInfoOneOptionPerHeight` and `TestParseTwitterFormats`.
