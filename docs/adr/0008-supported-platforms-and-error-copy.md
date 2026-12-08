# 0008. Supported platforms and error copy

- Status: Accepted
- Date: 2026-11-21

## Context

The site claimed "1000+ sites" plus Reddit and Threads. Testing on 2026-11-21:

| Platform | Result |
| -------- | ------ |
| YouTube, Facebook, Instagram, TikTok, Twitter/X, LinkedIn, Twitch, Pinterest, Bilibili | Pass |
| Reddit | Fails without cookies |
| Threads | No yt-dlp extractor |

Users also saw raw errors like "This site isn't supported, or the link is
invalid", which read as technical and vague.

## Decision

- Only list platforms that pass. Reddit, Threads and "1000+" were removed from
  the page, `utils/allowed.hosts.go` and the README.
- Unsupported hosts get a message naming the site:
  "We don't support Reddit downloads right now. Try YouTube, TikTok,
  Instagram, Twitter, etc." (`utils.UnsupportedMessage`).
- Input that is not a URL at all gets: "This is not a valid URL. Please paste
  a video link."
- yt-dlp errors go through `ytdlp.CleanError`; proxy/gateway errors never show
  raw HTML (`readError` in the frontend).

## Consequences

- Fewer broken promises. Re-test before adding a platform back.
