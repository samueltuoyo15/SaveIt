# SaveIt: Universal Video, Audio & Photo Downloader

<img src="/public/demo.gif" alt="SaveIt Demo">

Download videos, audios and photos from tons of apps. You just paste a link, and it handles all the heavy lifting of finding the right video formats and letting you download them directly. No ads, no popups, and no complicated software to install.

## What You Can Download

* **Videos**: Full HD (1080p), 2K, 4K, and smaller mobile-friendly MP4 formats from YouTube, TikTok, Instagram, Twitter / X, Facebook, LinkedIn, Twitch, Pinterest, and more.
* **Audios**: Extract clean audio-only tracks (M4A, MP3, WebM/Opus) directly from any supported video link for music, podcasts, or voice clips.
* **Photos & Carousels**: Automatically falls back to `gallery-dl` when you paste a photo post or multi-image carousel. Save individual original-resolution images or grab the entire carousel as a single ZIP archive.

## Usage

1. **Paste your link**: Copy a video, audio, or photo link from YouTube, TikTok, Instagram, Twitter / X, Facebook, LinkedIn, or Twitch and paste it into the input box (or tap the clipboard paste icon).
2. **Get Formats**: Click **Get Formats** to inspect available **Video**, **Audio**, or **Photos** options.
3. **Select Quality**: Pick the resolution, audio quality, single photo, or **All Photos (ZIP)** option you want.
4. **Download**: Click **Download** to prepare and save the file directly to your device.

## Installation

### Clone the Repository

```bash
git clone https://github.com/samueltuoyo15/SaveIt.git
cd SaveIt
```

### With Docker Compose (Recommended)

Handles Go, Redis, `yt-dlp`, `gallery-dl`, `deno`, and `ffmpeg` automatically:

```bash
docker compose up --build -d
```

Open `http://localhost:5000` in your browser.

### Without Docker

You will need Go 1.24+, `yt-dlp`, `gallery-dl`, `ffmpeg`, `deno` (or `node`), and a running Redis instance.

```bash
go run ./cmd/server/main.go
```

The server listens on `http://localhost:5000`.

## Architecture & Decisions

SaveIt runs a Go backend with background download jobs, Redis metadata caching, and direct-first extraction with residential proxy fallback:

* **Background Jobs (`internal/jobs`)**: Downloads run asynchronously with real-time progress polling and resumable file delivery via `GET /download/file`, avoiding proxy timeouts on large files.
* **Smart Format Selection (`internal/formats`)**: Picks the best compatible option per resolution (H.264 over VP9/AV1, progressive MP4s with audio over silent streams, automatic video+audio merging).
* **Photo Fallback (`internal/gallerydl`)**: If `yt-dlp` finds no video at a link, SaveIt automatically checks `gallery-dl` (direct-first, falling back to proxy only if needed) and packages multi-photo posts into ZIP archives.
* **Memory & Disk Safety**: Concurrency scales to container RAM, child process groups (`yt-dlp`, `deno`, `ffmpeg`, `gallery-dl`) are cleaned up on timeout/cancel, and finished files are bounded by TTL and `DOWNLOAD_MAX_DISK_MB`.

For full architectural rationale, see [docs/adr/](docs/adr/README.md).

## API Endpoints

* `POST /api/info`: Accepts `{"url": "..."}` and returns available video, audio, and photo formats (cached in Redis).
* `POST /api/download`: Starts or reuses a background download job for `{url, format, title}`.
* `GET /api/download/status?id=...`: Returns live download progress, phase, ETA, and status.
* `POST /api/download/cancel?id=...`: Cancels an in-flight download job.
* `GET /download/file?id=...`: Streams the completed video, audio, photo, or ZIP file with `Content-Length` and Range support.
* `GET /health`: Lightweight `200 OK` health check endpoint (`{"status":"ok"}`).

## Environment Variables

| Variable | Default | Description |
| :--- | :--- | :--- |
| `REDIS_URL` | `redis://localhost:6379` | Connection URL for the Redis server. |
| `PORT` | `5000` | Port the Go server listens on. |
| `DOCKER_ENV` | (not set) | Set to `true` in Docker to skip `.env` loading. |
| `DOWNLOAD_DIR` | `$TMPDIR/saveit` | Directory for finished downloads. Wiped on startup. |
| `DOWNLOAD_TTL_MIN` | `10` | Minutes to keep finished files for instant re-downloads. |
| `DOWNLOAD_MAX_DISK_MB` | `512` | Soft disk cap in MB; oldest finished files are evicted when exceeded. |
| `DOWNLOAD_TIMEOUT_MIN` | `45` | Hard timeout for a single download job. |
| `MAX_CONCURRENT_DOWNLOADS` | auto | Max parallel download jobs (auto-sized from container RAM). |
| `MAX_CONCURRENT_INFO` | auto | Max parallel metadata lookups (auto-sized from container RAM). |
| `YTDLP_CONCURRENT_FRAGMENTS` | `4` | Parallel fragment downloads per job. |
| `YTDLP_AUTO_UPDATE` | `true` | Runs `yt-dlp -U` on startup and every 12h. |
| `YTDLP_COOKIES_B64` | (not set) | Base64-encoded Netscape `cookies.txt` for YouTube auth. |
| `YTDLP_COOKIES_FILE` | (not set) | Path to a `cookies.txt` file on disk. |
| `DATAIMPULSE_PROXY_URL` | (not set) | Residential proxy URL used as fallback for blocked lookups/downloads. |
| `YTDLP_PROXY_DOWNLOADS` | `false` | Set to `true` to also route `yt-dlp` media downloads through the proxy. |

## License

This project is licensed under the MIT License. See [LICENSE](LICENSE).

## Author

**Samuel Tuoyo**

* LinkedIn: [https://linkedin.com/in/samueltuoyo](https://linkedin.com/in/samueltuoyo)
* X: [https://x.com/TuoyoS26091](https://x.com/TuoyoS26091)
