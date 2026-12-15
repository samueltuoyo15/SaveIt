# 0017. Audio conversion to MP3 and M4A

- Status: Accepted
- Date: 2026-12-14

## Context

The Audio tab only listed the audio streams a site offers. Many platforms
stream Opus in WebM, which iPhones and some other devices handle badly or not
at all, and users who want an MP3 had to convert the file themselves. yt-dlp
already ships the answer: `--extract-audio --audio-format mp3 --audio-quality 0`
downloads the best audio and lets ffmpeg write a compatible file. Sizes of
converted files are only known once ffmpeg finishes.

## Decision

- `formats.ParseInfo` adds two synthetic format ids ahead of the native
  audio-only options, whenever the info has at least one audio-only stream:
  `audio-mp3` and `audio-m4a`, with `ext` `mp3` / `m4a` and labels
  `MP3 (converted)` / `M4A (converted)`. They carry no filesize, so the UI
  shows no size badge and the clip size scaling skips them.
- A conversion is skipped when the site already streams that target: no
  converted MP3 when a native mp3 audio stream exists, no converted M4A when
  an mp4-family (mp4, m4a, m4v) audio stream exists. Sites that only publish
  combined video files still get no Audio tab, the same as before.
- No new request field: the format id selects the behaviour, so the API stays
  `format: "audio-mp3"` / `"audio-m4a"` and clips work with either. The info
  cache key goes from `info:v9:` to `info:v10:` because cached responses would
  otherwise lack the new options.
- `ytdlp.DownloadOpts` gains `AudioFormat`. When it is set, `DownloadArgs`
  selects `-f bestaudio/best` instead of `FormatID`, adds `--extract-audio
  --audio-format <fmt> --audio-quality 0`, and does not pass
  `--merge-output-format`. `jobs.runYTDLP` maps a synthetic id with
  `formats.ParseAudioConvertFormat` and leaves native streams untouched.
- A converted job that is also clipped passes `--force-keyframes-at-cuts`.
  Stream-copied cuts on WebM/Opus audio land on cluster boundaries and can
  return several extra seconds (a 10 second request came back as 20 seconds).
  The output is being re-encoded anyway, so an accurate cut is worth the extra
  pass there. Native streams keep the current stream-copy behaviour from ADR
  0015.
- The job key shape does not change: the format id is already part of the key,
  so `audio-mp3`, `audio-m4a` and the native stream get separate jobs, and a
  clip still adds its range.
- When yt-dlp logs `[ExtractAudio]`, the job phase becomes `converting` and the
  page says "Converting the audio to MP3." (or M4A). The finished file takes
  its extension from the output, so it is `Title.mp3` or
  `Title (clip 30s-1m15s).m4a`, and the existing `.mp3` / `.m4a` content types
  serve it.
- The web picker shows conversions first so the Audio tab opens on a format
  every phone plays, with the hint "Converted · plays anywhere". The Telegram
  bot reads the same `formats` array, so the two rows appear in its picker and
  download through the existing `Manager.StartClip` path with no bot changes.

## Consequences

- Any video with an audio-only stream can be saved as an iOS-friendly MP3 or
  M4A without the user touching ffmpeg, and the original streams stay one row
  below for anyone who wants them untouched.
- A converted job holds its download slot through the ffmpeg pass, which is
  CPU work on top of the network fetch. One slot per conversion is the cost of
  not queueing a separate conversion stage.
- Converted files have no size preview, because the output bitrate is not
  known until ffmpeg runs with `--audio-quality 0` (VBR).
- If the Audio tab should also appear for platforms that only expose combined
  video files, the gate (`len(bestAudio) > 0`) is the one line to relax, and
  `bestaudio/best` already downloads the combined file and extracts its audio.
