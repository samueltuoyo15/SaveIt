# Architecture Decision Records

Short notes on why SaveIt works the way it does. Read these before changing
anything listed here, and add a new record when you make a decision that
someone (including future you) might want to undo.

| #    | Decision                                                            | Status   |
| ---- | ------------------------------------------------------------------- | -------- |
| 0001 | [Downloads run as background jobs](0001-background-download-jobs.md) | Accepted |
| 0002 | [Proxy strategy and its cost](0002-proxy-strategy-and-cost.md)       | Accepted |
| 0003 | [Concurrency sized from container memory](0003-memory-and-concurrency-limits.md) | Accepted |
| 0004 | [Disk cap, short TTL, process-group cleanup](0004-disk-cap-ttl-and-process-cleanup.md) | Accepted |
| 0005 | [Format selection rules](0005-format-selection-rules.md)             | Accepted |
| 0006 | [Info cache and versioned keys](0006-info-cache-versioning.md)       | Accepted |
| 0007 | [Photos via gallery-dl fallback](0007-photos-via-gallery-dl.md)      | Accepted |
| 0008 | [Supported platforms and error copy](0008-supported-platforms-and-error-copy.md) | Accepted |
| 0009 | [Monitoring with Pxxl only, no status page](0009-monitoring-with-pxxl-only.md) | Accepted |
| 0010 | [yt-dlp auto-update and YouTube cookies](0010-ytdlp-auto-update-and-cookies.md) | Accepted |
| 0011 | [Lightweight Redis download stats](0011-redis-download-stats.md)    | Accepted |
| 0012 | [Progressive Web App (PWA) support](0012-pwa-support.md)            | Accepted |
| 0013 | [Opt-in Telegram bot front end](0013-telegram-bot.md)               | Accepted |
| 0014 | [Captions as first-class downloads](0014-captions.md)               | Accepted |
| 0015 | [Clip downloads by time range](0015-clip-downloads.md)              | Accepted |
| 0016 | [Clip range in the Telegram bot](0016-telegram-clips.md)             | Accepted |
| 0017 | [Audio conversion to MP3 and M4A](0017-audio-conversion.md)         | Accepted |
| 0018 | [Clip-to-GIF export](0018-clip-to-gif.md)                           | Accepted |

## Template

```markdown
# NNNN. Title

- Status: Proposed | Accepted | Superseded by NNNN
- Date: YYYY-MM-DD

## Context
What problem forced a decision.

## Decision
What we chose.

## Consequences
What gets better, what gets worse, what to watch.
```
