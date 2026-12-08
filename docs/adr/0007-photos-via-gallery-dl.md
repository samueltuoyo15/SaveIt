# 0007. Photos via gallery-dl fallback

- Status: Accepted
- Date: 2026-11-26

## Context

Users paste photo posts and carousels (Twitter photos, Instagram carousels).
yt-dlp only handles video and audio, so those failed with "No video was found".

Single images are easy to save from a browser, so this is not a core feature.
It matters for Instagram (which blocks right-click) and multi-photo posts.

## Decision

- `gallery-dl` is installed in the image (`apk add gallery-dl`).
- `/api/info` tries yt-dlp first. Only if it reports no video (or returns no
  formats) do we call `gallerydl.FetchPhotos`.
- Photos appear under a third tab: Video | Audio | Photos. Multi-photo posts
  get an "All Photos (ZIP)" option built with `archive/zip`; single photos are
  downloaded with `--range N`.
- Format IDs are `photo-N` and `photo-all-zip`; `jobs.download` routes those to
  gallery-dl.

## Consequences

- Video stays fast: gallery-dl never runs for normal video links.
- gallery-dl extractors (Instagram especially) break more often and may need
  login cookies. Keep it a quiet fallback.
- Known gap: gallery-dl looks for cookies at `COOKIES_FILE` or
  `$TMP/saveit_cookies.txt`, while yt-dlp writes `$TMP/saveit-cookies.txt`
  (dash). They do not share cookies today.
