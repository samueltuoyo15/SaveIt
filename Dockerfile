# ---- build ----
FROM docker.io/library/golang:1.24-alpine AS build
WORKDIR /src
COPY go.mod go.sum ./
RUN go mod download
COPY . .
RUN CGO_ENABLED=0 go build -trimpath -ldflags="-s -w" -o /out/app ./cmd/server/

# ---- runtime ----
# Base on the official bgutil Deno image so both Deno (for yt-dlp's YouTube JS
# challenges) and the bgutil PO token server (in /app) are pre-cached.
FROM docker.io/brainicism/bgutil-ytdlp-pot-provider:2.0.2-deno
USER root

# ffmpeg: merging video+audio. python3: runs the yt-dlp zipapp.
# tini: reaps orphaned child processes (we run as PID 1).
RUN apt-get update && \
    apt-get install -y --no-install-recommends \
        ca-certificates ffmpeg python3 curl tini gallery-dl unzip && \
    rm -rf /var/lib/apt/lists/*

# Latest yt-dlp at build time. The server also runs `yt-dlp -U` on startup and
# periodically (YTDLP_AUTO_UPDATE), because YouTube breaks old versions fast.
RUN curl -fsSL https://github.com/yt-dlp/yt-dlp/releases/latest/download/yt-dlp -o /usr/local/bin/yt-dlp && \
    chmod a+rx /usr/local/bin/yt-dlp && \
    yt-dlp --version

# Install the matching bgutil yt-dlp plugin so yt-dlp automatically fetches
# YouTube Proof-of-Origin tokens from our local 127.0.0.1:4416 server.
RUN mkdir -p /etc/yt-dlp/plugins/bgutil-ytdlp-pot-provider && \
    curl -fsSL https://github.com/Brainicism/bgutil-ytdlp-pot-provider/releases/download/2.0.2/bgutil-ytdlp-pot-provider.zip -o /tmp/bgutil.zip && \
    unzip -q /tmp/bgutil.zip -d /etc/yt-dlp/plugins/bgutil-ytdlp-pot-provider && \
    rm -f /tmp/bgutil.zip

WORKDIR /srv/saveit
COPY --from=build /out/app ./app
COPY static ./static
COPY templates ./templates
COPY public ./public

# Deno (used by yt-dlp for YouTube) otherwise grabs ~335 MB per call, which gets
# the whole container OOM-killed on small plans. Capped it peaks around 150 MB.
ENV DENO_V8_FLAGS=--max-old-space-size=96,--max-semi-space-size=4
ENV YTDLP_POT_DIR=/app
ENV DOCKER_ENV=true
EXPOSE 5000
ENTRYPOINT ["/usr/bin/tini", "--"]
CMD ["./app"]
