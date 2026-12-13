# 0013. Opt-in Telegram bot front end

- Status: Accepted
- Date: 2026-12-12

## Context

Users often share video and photo links in chat apps on mobile and want the file
back without switching to a browser. Adding a Telegram bot should reuse SaveIt's
existing extraction, caching, concurrency, and disk-cap machinery without adding
new dependencies, separate worker pools, or extra memory pressure.

## Decision

`internal/telegram` runs as an opt-in front end inside `cmd/server/main.go`:

- **Opt-in startup:** The bot only starts when `TELEGRAM_BOT_TOKEN` is set. When
  unset, no goroutine is started and no outbound Telegram calls are made.
- **Stdlib-only long polling:** `api.go` talks directly to the Bot API over
  `net/http` using `getUpdates` (50s long poll, 75s request timeout) so `go.mod`
  gains zero new dependencies and local setups need no public webhook URL. HTTP
  409 conflicts (another instance polling the same token) are logged once and
  backed off to 30 seconds.
- **Shared pipeline:** The bot calls `utils.ValidateURL`, `utils.UnsupportedMessage`,
  `Handler.Lookup` (sharing the `info:v6` Redis cache, single-flight dedupe, and
  `infoSlots` cap), and `jobs.Manager` (sharing concurrency, disk cap, TTL, and
  job deduplication across web and bot users). Cancelling goes through
  `Manager.Cancel`, so a bot user leaving never stops a download a web user is
  still waiting on.
- **Per-chat limit and progress polling:** Each private chat gets at most one
  active lookup or download. While a job runs, the bot polls `Manager.Get` every
  3 seconds, editing one status message in place and keeping the job from being
  reaped as abandoned (`AbandonAfter = 2m`). In group chats, only commands get a
  one-line pointer to DM the bot.
- **Short button keys:** Telegram caps `callback_data` at 64 bytes, smaller than
  a URL plus format ID. Inline buttons carry `d:<key>:<index>` into an in-memory
  offer map that expires with `DOWNLOAD_TTL_MIN`.
- **Streamed uploads and 50 MB fallback:** Files up to 50 MB stream straight
  from disk via `io.MultiReader` with an exact `Content-Length` (no full-file
  buffering in RAM) using `sendVideo` (MP4), `sendAudio` (M4A/MP3), `sendPhoto`
  (images up to 10 MB), or `sendDocument` (WebM, ZIP, larger images). Files over
  the 50 MB cloud Bot API limit (or rejected uploads) return a
  `<PUBLIC_BASE_URL>/download/file?id=...` link when `PUBLIC_BASE_URL` is set,
  or point the user to the website otherwise.

## Consequences

- Bot and web users share cached lookups and in-flight download jobs with zero
  extra dependencies and negligible RAM overhead.
- Long polling requires a single server instance per bot token; running multiple
  replicas against the same token triggers 409 conflicts and requires switching
  to webhooks or dedicating one replica to polling.
- Offer button state lives in memory, matching `internal/jobs` (see 0001): after
  a restart or TTL expiry, tapping an old button asks the user to resend the
  link.
