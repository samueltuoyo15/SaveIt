# 0016. Clip range in the Telegram bot

- Status: Accepted
- Date: 2026-12-14

## Context

ADR 0015 added clip downloads to the website and the API, but the Telegram bot
starts a download the moment a format button is tapped and has no way to ask
for a time range first. Callback data is capped at 64 bytes and cannot carry a
range, and the bot has no text input step. A clip needs one extra turn of the
conversation, and it must not break the existing `d:<key>:<index>` buttons.

## Decision

- The format picker gets one extra row. Without a range it is a single
  "Clip a range" button (`k:<key>`). With a range it becomes "Change clip"
  (`k:<key>`) and "Full video" (`n:<key>`), and the heading reads
  `Title` then `Clip 0:10-1:15` so the range is visible before downloading.
- Tapping "Clip a range" does not claim the chat. It stores
  `pendingClip{key, msgID, expires}` for that chat and edits the message to ask
  for a range, with the existing Cancel button. The next non-command message
  from that chat is read as `start-end`.
- The reply accepts `0:10-1:15`, `90-120` and `1:02:05-1:03:00`. Parsing is
  local to the telegram package, but validation calls `jobs.Clip.Validate` so
  the bot and the website reject the same ranges with the same messages.
- An invalid reply re-asks with the specific reason ("Clip end must be after
  the start."). A link supersedes the prompt and goes through the normal lookup.
  A prompt older than the download TTL answers "That clip request expired".
  Cancel clears it.
- The range lives on the `offer`, so the format buttons stay
  `d:<key>:<index>` and no callback payload grows. The bot's `Downloads`
  interface takes the clip: `Start(url, format, title, clip)` and forwards to
  `Manager.StartClip`. The job filename and the Telegram caption include the
  range, and the "Starting ..." message shows it too.

## Consequences

- A chat can clip a video in two extra taps and one short text reply, and can
  go back to the full file with "Full video" without resending the link.
- The pending prompt is in memory with the offers. A restart or the TTL drops
  it, and the chat simply sends the link again.
- "Clip a range" while a download is running answers "Still working on your
  last one.", the same as any other tap during a download.
- The bot formats times with `clockText` (0:10-1:15) in messages; the finished
  file keeps the job manager's compact form, `<title> (clip 10s-1m15s).mp4`.
