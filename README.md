# SaveIt: Reliable Video, Audio & Photo Downloader

<img src="/public/demo.gif" alt="SaveIt. Demo">

Download videos, audios and photos from tons of apps. You just paste a link, and it handles all the heavy lifting of finding the right video formats and letting you download them directly. No complicated software to install on your computer, just a simple web interface that gets the job done.

## Installation

To get SaveIt up and running on your local machine, follow these steps.

### Clone the Repository

First, grab a copy of the project:

```bash
git clone https://github.com/samueltuoyo15/SaveIt.git
cd SaveIt
```

### With Docker Compose (Recommended)

This is the easiest way to run SaveIt, as it handles all dependencies like Redis and `yt-dlp`.

```bash
cp .env.example .env
docker compose up --build -d
```

Once the containers are running, you can access the application in your browser at `http://localhost:5000`.

### Without Docker

If you prefer to run it directly, you'll need Go 1.24+, `yt-dlp`, `ffmpeg`, and a running Redis instance installed on your system.

1.  **Install Dependencies**: Ensure you have Go 1.24+, `yt-dlp`, and `ffmpeg` installed.
2.  **Configure Environment**: Copy `.env.example` to `.env` (when running locally on your own machine, you do **not** need a residential proxy; leave `YTDLP_PROXY_URL` empty):
    ```bash
    cp .env.example .env
    ```
3.  **Start Redis**: Make sure your Redis server is running.
4.  **Run the application**:
    ```bash
    go run ./cmd/server/main.go
    ```

The application will then be available on `http://localhost:5000`.

## Usage

Using SaveIt is straightforward:

1.  **Paste your link**: Just copy a video, audio, or photo link from any of the supported platforms (YouTube, TikTok, Instagram, Twitter / X, Facebook, LinkedIn, Twitch, etc.) and paste it into the input field on the homepage.
2.  **Get Formats**: Click the 'Get Formats' button. The app will fetch the media details and available **Video**, **Audio**, **Captions**, or **Photos** options.
3.  **Select Quality**: Choose your preferred video resolution, audio-only track (original stream, or converted to **MP3** or **M4A** when you want a file every device plays), caption language, single photo, or **All Photos (ZIP)** archive from the options presented. Tick **Clip to a time range** to save only the part you need.
4.  **Download**: Click the 'Download' button, and your file will start downloading directly to your device.

### Telegram Bot (Optional)

SaveIt includes an optional Telegram bot that shares the same lookup cache, format picker, and download queue as the web app.

1. Create a bot with [@BotFather](https://t.me/BotFather) and set `TELEGRAM_BOT_TOKEN` in `.env` (leave it empty to keep the bot disabled).
2. Optionally set `PUBLIC_BASE_URL` (for example `https://saveit.example.com`) so files over Telegram's 50 MB upload limit get a temporary `/download/file` link instead.
3. Open a private chat with your bot, send any supported link, and tap a format (or **Captions (SRT)**) to receive the video, audio, captions, or photo directly in the chat. Tap **Clip a range** first, then send a range like `0:10-1:15`, to get only that segment.

## Features

*   **Wide Platform Support**: SaveIt downloads videos, audios, and photos from major platforms, including YouTube, TikTok, Instagram, Twitter / X, Facebook, LinkedIn, and Twitch, powered by `yt-dlp` and `gallery-dl`.
*   **Audio Extraction & Photo Galleries**: Extract clean audio-only tracks (M4A, MP3, WebM/Opus) from any video, or convert the best audio to MP3 or M4A for phones that cannot play WebM/Opus, and paste photo posts and multi-image carousels to download original images individually or packaged together as a single ZIP archive.
*   **Captions (SRT)**: Download human-written or auto-generated caption tracks as SRT files. The original language and English are listed first, so the right track is one tap away.
*   **Clip to a Time Range & GIF Export**: Download only the part you need. Tick "Clip to a time range", enter a start and end time, and just that segment is fetched and saved. For short video clips (up to 15 seconds), tick "Save as GIF" to export a looped GIF directly.
*   **Video Format Selection**: After pasting a URL, the application quickly presents you with various video and audio quality options, allowing you to choose the exact format you need.
    ```mermaid
    sequenceDiagram
      actor User
      participant WebClient as "Web Client"
      participant GoBackend as "Go Backend (API)"
      participant YTDLP as "yt-dlp Process"
      participant Proxy as "Residential / ISP Proxy"
      participant RedisCache as "Redis Cache"

      User->>WebClient: Pastes video URL
      WebClient->>GoBackend: POST /api/info (URL)
      GoBackend->>RedisCache: Check cache for video info
      alt Cache Hit
        RedisCache-->>GoBackend: Cached info
        GoBackend-->>WebClient: Video Info (from cache)
      else Cache Miss
        RedisCache-->>GoBackend: No cached info
        GoBackend->>YTDLP: Fetch video metadata
        opt Proxy Configured (YTDLP_PROXY_URL)
          YTDLP->>Proxy: Route query via residential IP (~30 KB)
          Proxy-->>YTDLP: Return unblocked JSON metadata
        end
        YTDLP-->>GoBackend: Raw metadata (JSON)
        GoBackend->>GoBackend: Parse and format info
        GoBackend->>RedisCache: Store formatted info
        RedisCache-->>GoBackend: Acknowledged
        GoBackend-->>WebClient: Formatted video info
      end
      WebClient->>User: Displays video details & formats
    ```
*   **Fast Metadata Fetching**: To ensure a speedy experience, SaveIt uses Redis to cache video metadata. This means if someone has recently looked up a video, the information appears almost instantly for subsequent requests.
*   **Direct Download Streaming**: Once you select your desired format, SaveIt streams the video content directly to your browser for download, without storing the full video on its server.
    ```mermaid
    sequenceDiagram
      actor User
      participant WebClient as "Web Client"
      participant GoBackend as "Go Backend (API)"
      participant YTDLP as "yt-dlp Process"
      participant CDN as "Media CDN (e.g. Meta / Google)"

      User->>WebClient: Selects format & clicks Download
      WebClient->>GoBackend: POST /api/download (URL, format)
      GoBackend->>YTDLP: Start background download job
      Note over YTDLP,CDN: Direct unproxied stream (saves 99.9% proxy bandwidth)
      YTDLP->>CDN: Fetch video chunks (50-200 MB)
      CDN-->>YTDLP: Stream video data
      YTDLP-->>GoBackend: Save output file
      GoBackend-->>WebClient: Stream finished file via /download/file
      WebClient->>User: Downloads video file
    ```
*   **Containerized Deployment**: With Docker and Docker Compose, setting up SaveIt is a breeze. It creates an isolated environment, making deployment simple and consistent across different systems.

## System Architecture / Design

SaveIt employs a high-efficiency client-server architecture. It uses a **two-phase proxy strategy**: lightweight metadata lookups (~30 KB) route through residential proxies to defeat datacenter anti-bot filters, while heavy video streams (50-200 MB) download directly to conserve bandwidth.

```mermaid
flowchart LR
    WebClient["Web Client (Browser)"]
    GoBackend["Go Backend (API Server)"]
    Redis[("Redis Cache")]
    YTDLP["yt-dlp / FFmpeg"]
    ResidentialProxy["Residential / ISP Proxy<br/>(Fallback & YouTube)"]
    DirectCDN["Direct Media CDN<br/>(Phase 2: Video Stream 50-200 MB)"]

    WebClient -- "HTTP Requests" --> GoBackend
    GoBackend -- "Query / Store" --> Redis
    GoBackend -- "Spawns" --> YTDLP
    YTDLP -- "Bypass anti-bot checks" --> ResidentialProxy
    YTDLP -- "Direct download (unproxied)" --> DirectCDN

    style WebClient fill:#1e1b4b,stroke:#6366f1,stroke-width:2px,color:#fff
    style GoBackend fill:#2e1065,stroke:#8b5cf6,stroke-width:2px,color:#fff
    style Redis fill:#4c0519,stroke:#ef4444,stroke-width:2px,color:#fff
    style YTDLP fill:#220921,stroke:#d4036a,stroke-width:2px,color:#fff
    style ResidentialProxy fill:#064e3b,stroke:#10b981,stroke-width:2px,color:#fff
    style DirectCDN fill:#1e293b,stroke:#94a3b8,stroke-width:2px,color:#fff
```

## Technologies Used

| Technology         | Description                                     |
| :----------------- | :---------------------------------------------- |
| **Go**             | Powers the fast and concurrent backend API.     |
| **yt-dlp**         | Handles robust video and audio metadata extraction and streaming. |
| **gallery-dl**     | Handles photo posts and multi-image carousel extraction. |
| **FFmpeg**         | Used by `yt-dlp` for video format merging and processing. |
| **Redis**          | Provides high-performance caching for video metadata. |
| **Docker**         | Containerizes the application for easy deployment. |
| **Docker Compose** | Orchestrates multi-container setup with Redis.   |
| **Vanilla JS**     | Drives the simple and responsive frontend interface. |

## API Documentation

SaveIt exposes two main API endpoints for fetching video information and initiating downloads.

#### POST /api/info

**Description**: Fetches detailed metadata for a given video URL, including available formats and their properties. Responses are cached for faster retrieval.

**Request**:
```json
{
  "url": "https://www.youtube.com/watch?v=dQw4w9WgXcQ"
}
```

**Response**:
```json
{
  "id": "dQw4w9WgXcQ",
  "title": "Rick Astley - Never Gonna Give You Up (Official Music Video)",
  "author": "RickAstley",
  "thumbnail": "https://i.ytimg.com/vi/dQw4w9WgXcQ/hq720.jpg",
  "url": "https://www.youtube.com/watch?v=dQw4w9WgXcQ",
  "duration": 213,
  "formats": [
    {
      "format_id": "22",
      "label": "720p MP4 10MB",
      "ext": "mp4",
      "height": 720,
      "filesize": 10485760,
      "filesize_approx": false,
      "has_video": true,
      "has_audio": true
    },
    {
      "format_id": "18",
      "label": "360p MP4 5MB",
      "ext": "mp4",
      "height": 360,
      "filesize": 5242880,
      "filesize_approx": false,
      "has_video": true,
      "has_audio": true
    },
    {
      "format_id": "audio-mp3",
      "label": "MP3 (converted)",
      "ext": "mp3",
      "height": 0,
      "filesize": 0,
      "filesize_approx": false,
      "has_video": false,
      "has_audio": true
    },
    {
      "format_id": "251",
      "label": "Audio only (WEBM 192k 2MB)",
      "ext": "webm",
      "height": 0,
      "filesize": 2097152,
      "filesize_approx": false,
      "has_video": false,
      "has_audio": true
    }
  ]
}
```

**Errors**:
*   `400 Bad Request`: If the request body is invalid or the `url` field is missing/malformed.
*   `405 Method Not Allowed`: If the request method is not POST.
*   `400 Bad Request`: If the provided URL is unsupported or invalid.
*   `502 Bad Gateway`: If `yt-dlp` fails to fetch video information.
*   `500 Internal Server Error`: If the backend fails to parse the video metadata.

Caption tracks are returned in the `subtitles` array (`format_id` values such as
`subs-en` or `subs-auto-en`). Passing one of those ids to `/api/download`
fetches just the SRT file, without downloading any media.

Two synthetic audio ids appear first in the audio options: `audio-mp3` and
`audio-m4a`. Passing one of them downloads the best audio stream and converts
it with ffmpeg (`--extract-audio --audio-format mp3|m4a --audio-quality 0`), so
the result plays on any phone even when the site only streams WebM/Opus.
`audio-m4a` is left out when the site already offers an M4A/MP4 audio track,
and `audio-mp3` is left out when it already offers an MP3. Both can be combined
with `start` and `end`.

#### POST /api/download

**Description**: Starts a background download job and returns its snapshot. Poll `/api/download/status?id=...` until `status` is `done`, then fetch `/download/file?id=...`.

**Request**:
```json
{
  "url": "https://www.youtube.com/watch?v=dQw4w9WgXcQ",
  "format": "22",
  "title": "Rick Astley - Never Gonna Give You Up",
  "start": 30,
  "end": 75
}
```

*   `start` and `end` (integers, optional): seconds that clip the download to a time range. Omit both for the full file. Clips are only available for video and audio formats.

**Errors**:
*   `400 Bad Request`: Invalid URL, format, or clip range.

#### GET /download

**Description**: Streams the selected video format directly to the client for download.

**Parameters (Query String)**:
*   `url` (string, required): The URL of the video to download.
*   `format` (string, required): The `format_id` obtained from the `/api/info` endpoint.
*   `filename` (string, optional): The desired filename for the downloaded file. Defaults to `video.mp4`.

**Request**:
`GET /download?url=https://www.youtube.com/watch?v=dQw4w9WgXcQ&format=22&filename=Rick_Astley_Never_Gonna_Give_You_Up.mp4`

**Response**:
A direct video stream (e.g., `video/mp4` content) which triggers a file download in the browser.

**Errors**:
*   `400 Bad Request`: If `url` or `format` parameters are missing or invalid.
*   `500 Internal Server Error`: If `yt-dlp` fails to stream the video.

### Environment Variables

| Variable    | Default             | Description                                          |
| :---------- | :------------------ | :--------------------------------------------------- |
| `REDIS_URL` | `redis://localhost:6379` | The connection URL for the Redis server.             |
| `PORT`      | `5000`              | The port on which the Go server will listen.         |
| `DOCKER_ENV` | (not set)          | Set to `true` when running in Docker to prevent `.env` loading. |
| `DOWNLOAD_DIR` | `$TMPDIR/saveit` | Where finished downloads are kept (use a disk path, not tmpfs). Wiped on startup. |
| `MAX_CONCURRENT_DOWNLOADS` | `2` | yt-dlp processes allowed at once; extra jobs queue. Raise only with more RAM. |
| `YTDLP_CONCURRENT_FRAGMENTS` | `4` | Parallel fragment downloads per job. |
| `DOWNLOAD_TIMEOUT_MIN` | `45` | Hard limit for a single download job. |
| `DOWNLOAD_TTL_MIN` | `10` | How long a finished file is kept so repeat downloads are instant. |
| `YTDLP_AUTO_UPDATE` | `true` | Run `yt-dlp -U` on startup and every 12h. YouTube breaks old versions (HTTP 403) quickly. |
| `YTDLP_COOKIES_B64` | (not set) | Base64 of a YouTube `cookies.txt` (throwaway account). Fixes "Sign in to confirm you're not a bot" on server IPs. Or use `YTDLP_COOKIES_FILE` with a path. |
| `YTDLP_PROXY_URL` | (not set) | Optional residential or ISP HTTP proxy URL for YouTube and fallback metadata/caption requests when datacenter IPs are blocked. |
| `YTDLP_DOWNLOAD_PROXY_URL` | (not set) | Optional separate HTTP proxy URL used only as a fallback if direct media downloads fail (keeps rotating lookup bandwidth untouched). |
| `YTDLP_PROXY_DOWNLOADS` | `false` | Optional boolean (`true`/`false`). Set to `true` to also fall back to `YTDLP_PROXY_URL` when `YTDLP_DOWNLOAD_PROXY_URL` is unset. |
| `TELEGRAM_BOT_TOKEN` | (not set) | Optional Telegram Bot API token from `@BotFather`. When unset, the bot does not start. |
| `PUBLIC_BASE_URL` | (not set) | Optional public base URL of this SaveIt instance (e.g. `https://saveit.example.com`) used by the Telegram bot to link files larger than 50 MB. |

## Contributing

We welcome clean, fast, zero-slop contributions to SaveIt! Read [CONTRIBUTING.md](https://github.com/samueltuoyo15/SaveIt/blob/main/CONTRIBUTING.md) first.

> **Help Wanted (Chrome Extension):** We are currently looking for contributors to build a lightweight, blazing-fast Manifest V3 Chromium extension so users can download videos without leaving the page. Pick up [Issue #2](https://github.com/samueltuoyo15/SaveIt/issues/2) if you want to build it!

1.  Fork the repository.
2.  Create a new branch for your feature or bugfix: `git checkout -b feature/your-feature`.
3.  Commit your changes with a clear message: `git commit -m "feat: your change"`.
4.  Verify `go test ./...` passes, push your branch, and open a Pull Request.

## License

This project is licensed under the MIT License. You can find the full text of the license here: [LICENSE](https://github.com/samueltuoyo15/SaveIt/blob/main/LICENSE)

## Author Info

**Samuel Tuoyo**

*   LinkedIn: [https://linkedin.com/in/samueltuoyo](https://linkedin.com/in/samueltuoyo)
*   X: [https://x.com/TuoyoS26091](https://x.com/TuoyoS26091)

---
[![Built with Go](https://img.shields.io/badge/Go-1.24-00ADD8?style=flat-square&logo=go)](https://golang.org/)
[![Powered by Redis](https://img.shields.io/badge/Redis-FF4438?style=flat-square&logo=redis&logoColor=white)](https://redis.io/)
[![Docker Compose](https://img.shields.io/badge/Docker%20Compose-2496ED?style=flat-square&logo=docker&logoColor=white)](https://docs.docker.com/compose/)
[![License: MIT](https://img.shields.io/badge/License-MIT-yellow.svg)](https://opensource.org/licenses/MIT)
[![Readme was generated by Dokugen](https://img.shields.io/badge/Readme%20was%20generated%20by-Dokugen-brightgreen)](https://dokugen.samueltuoyo.com)