package ytdlp

import (
	"errors"
	"slices"
	"strings"
	"testing"
)

func TestIsYouTubeURL(t *testing.T) {
	cases := []struct {
		url  string
		want bool
	}{
		{"https://www.youtube.com/watch?v=abc", true},
		{"https://youtube.com/shorts/abc", true},
		{"https://m.youtube.com/watch?v=abc", true},
		{"https://youtu.be/abc", true},
		{"https://www.tiktok.com/@u/video/1", false},
		{"https://x.com/u/status/1", false},
		{"https://www.instagram.com/reel/abc/", false},
		{"https://notyoutube.com/watch?v=abc", false},
	}
	for _, tc := range cases {
		if got := IsYouTubeURL(tc.url); got != tc.want {
			t.Errorf("IsYouTubeURL(%q) = %v, want %v", tc.url, got, tc.want)
		}
	}
}

func TestDownloadArgsProxyToggle(t *testing.T) {
	t.Setenv("YTDLP_PROXY_URL", "http://u:p@lookup.local:8080")
	t.Setenv("YTDLP_DOWNLOAD_PROXY_URL", "")
	t.Setenv("YTDLP_PROXY_DOWNLOADS", "false")

	if ProxyDownloadsEnabled() {
		t.Fatal("ProxyDownloadsEnabled must be false when download proxy is unset and YTDLP_PROXY_DOWNLOADS=false")
	}

	direct := DownloadArgs(DownloadOpts{URL: "https://x.com/u/status/1", FormatID: "best", OutTemplate: "/tmp/out.%(ext)s"})
	if slices.Contains(direct, "--proxy") {
		t.Fatalf("direct DownloadArgs must not contain --proxy: %v", direct)
	}

	t.Setenv("YTDLP_DOWNLOAD_PROXY_URL", "http://u:p@static.local:41811")
	if !ProxyDownloadsEnabled() {
		t.Fatal("ProxyDownloadsEnabled must be true when YTDLP_DOWNLOAD_PROXY_URL is set")
	}
	proxied := DownloadArgs(DownloadOpts{URL: "https://www.youtube.com/watch?v=1", FormatID: "best", OutTemplate: "/tmp/out.%(ext)s", UseProxy: true})
	pi := slices.Index(proxied, "--proxy")
	if pi < 0 || pi+1 >= len(proxied) || proxied[pi+1] != "http://u:p@static.local:41811" {
		t.Fatalf("proxied DownloadArgs must use YTDLP_DOWNLOAD_PROXY_URL: %v", proxied)
	}
}

func TestSubtitleArgs(t *testing.T) {
	t.Setenv("YTDLP_PROXY_URL", "")

	manual := SubtitleArgs("https://youtu.be/abc", "en", false, "/tmp/out.%(ext)s", false)
	if !slices.Contains(manual, "--write-subs") || slices.Contains(manual, "--write-auto-subs") {
		t.Fatalf("manual captions must use --write-subs only: %v", manual)
	}
	if !slices.Contains(manual, "--skip-download") || !slices.Contains(manual, "--convert-subs") {
		t.Fatalf("captions must be fetched without media and converted: %v", manual)
	}
	i := slices.Index(manual, "--sub-langs")
	if i < 0 || i+1 >= len(manual) || manual[i+1] != "en" {
		t.Fatalf("--sub-langs must carry the language: %v", manual)
	}
	if last := manual[len(manual)-1]; last != "https://youtu.be/abc" {
		t.Fatalf("url must be the last argument: %v", manual)
	}

	auto := SubtitleArgs("https://youtu.be/abc", "en", true, "/tmp/out.%(ext)s", false)
	if !slices.Contains(auto, "--write-auto-subs") || slices.Contains(auto, "--write-subs") {
		t.Fatalf("auto captions must use --write-auto-subs only: %v", auto)
	}
}

func TestDownloadArgsSection(t *testing.T) {
	t.Setenv("YTDLP_PROXY_URL", "")

	full := DownloadArgs(DownloadOpts{URL: "https://youtu.be/abc", FormatID: "22", OutTemplate: "/tmp/out.%(ext)s"})
	if slices.Contains(full, "--download-sections") {
		t.Fatalf("a full download must not pass --download-sections: %v", full)
	}

	clip := DownloadArgs(DownloadOpts{URL: "https://youtu.be/abc", FormatID: "22", OutTemplate: "/tmp/out.%(ext)s", Section: "*30-75"})
	i := slices.Index(clip, "--download-sections")
	if i < 0 || i+1 >= len(clip) || clip[i+1] != "*30-75" {
		t.Fatalf("--download-sections must carry the range: %v", clip)
	}
	if clip[len(clip)-1] != "https://youtu.be/abc" {
		t.Fatalf("url must stay the last argument: %v", clip)
	}
}

func TestDownloadArgsAudioConversion(t *testing.T) {
	t.Setenv("YTDLP_PROXY_URL", "")

	args := DownloadArgs(DownloadOpts{
		URL: "https://youtu.be/abc", FormatID: "audio-mp3", AudioFormat: "mp3",
		OutTemplate: "/tmp/out.%(ext)s", Section: "*30-75",
	})
	fi := slices.Index(args, "-f")
	if fi < 0 || fi+1 >= len(args) || args[fi+1] != "bestaudio/best" {
		t.Fatalf("converted audio must select bestaudio/best, not the synthetic id: %v", args)
	}
	for _, want := range []string{"--extract-audio"} {
		if !slices.Contains(args, want) {
			t.Fatalf("converted audio must pass %s: %v", want, args)
		}
	}
	ai := slices.Index(args, "--audio-format")
	if ai < 0 || ai+1 >= len(args) || args[ai+1] != "mp3" {
		t.Fatalf("--audio-format must carry mp3: %v", args)
	}
	qi := slices.Index(args, "--audio-quality")
	if qi < 0 || qi+1 >= len(args) || args[qi+1] != "0" {
		t.Fatalf("--audio-quality must be 0 (best): %v", args)
	}
	if slices.Contains(args, "--merge-output-format") {
		t.Fatalf("converted audio must not ask yt-dlp to merge into mp4: %v", args)
	}
	if !slices.Contains(args, "--force-keyframes-at-cuts") {
		t.Fatalf("a clipped conversion must ask for an accurate cut: %v", args)
	}
	si := slices.Index(args, "--download-sections")
	if si < 0 || si+1 >= len(args) || args[si+1] != "*30-75" {
		t.Fatalf("a clip and a conversion must combine: %v", args)
	}
	if args[len(args)-1] != "https://youtu.be/abc" {
		t.Fatalf("url must stay the last argument: %v", args)
	}

	plain := DownloadArgs(DownloadOpts{URL: "https://youtu.be/abc", FormatID: "251", OutTemplate: "/tmp/out.%(ext)s"})
	if slices.Contains(plain, "--extract-audio") || slices.Contains(plain, "--force-keyframes-at-cuts") {
		t.Fatalf("a native audio stream must not be re-encoded or forced: %v", plain)
	}

	full := DownloadArgs(DownloadOpts{URL: "https://youtu.be/abc", FormatID: "audio-mp3", AudioFormat: "mp3", OutTemplate: "/tmp/out.%(ext)s"})
	if slices.Contains(full, "--force-keyframes-at-cuts") {
		t.Fatalf("an unclipped conversion must not ask yt-dlp to re-encode cuts: %v", full)
	}
}

func TestIsTerminalErr(t *testing.T) {
	if IsTerminalErr(errors.New("This platform requires account authentication or is blocking automated requests.")) {
		t.Fatal("bot check must be retryable on a rotating proxy")
	}
	proxyMsg := CleanError("ERROR: Got error: ('Unable to connect to proxy', OSError('Tunnel connection failed: 502 Bad Gateway')). Giving up after 5 retries")
	if proxyMsg != "Connection to the download server dropped. Please try again." {
		t.Fatalf("unexpected cleaned proxy error: %q", proxyMsg)
	}
	if IsTerminalErr(errors.New(proxyMsg)) {
		t.Fatal("proxy tunnel drop must be retryable on a rotating proxy")
	}
	ffmpegMsg := CleanError("ERROR: ffmpeg exited with code 8")
	if ffmpegMsg != "Download stream was interrupted. Please try again." {
		t.Fatalf("unexpected cleaned ffmpeg error: %q", ffmpegMsg)
	}
	if IsTerminalErr(errors.New(ffmpegMsg)) {
		t.Fatal("interrupted ffmpeg stream must be retryable")
	}
	if !IsTerminalErr(errors.New("This video is private.")) {
		t.Fatal("private video error must be terminal")
	}
}

func TestStickyProxyURLAndFallback(t *testing.T) {
	raw := "http://user1:pass1@thehub.proxy-cheap.com:8080"
	s1 := StickyProxyURL(raw)
	s2 := StickyProxyURL(raw)
	if !strings.Contains(s1, ":pass1_session-") || !strings.Contains(s1, "_ttl-10@thehub.proxy-cheap.com:8080") {
		t.Fatalf("unexpected sticky proxy URL: %q", s1)
	}
	if s1 == s2 {
		t.Fatalf("expected distinct session IDs across calls, got %q", s1)
	}
	if got := StickyProxyURL(s1); got != s1 {
		t.Fatalf("already-sticky URL must stay unchanged: got %q want %q", got, s1)
	}
	static := "http://u:p@31.133.93.140:41811"
	if got := StickyProxyURL(static); got != static {
		t.Fatalf("non-proxy-cheap URL must stay unchanged: got %q", got)
	}

	t.Setenv("YTDLP_PROXY_URL", raw)
	t.Setenv("YTDLP_DOWNLOAD_PROXY_URL", static)
	if got := DownloadProxyURL(); got != static {
		t.Fatalf("DownloadProxyURL = %q, want static %q", got, static)
	}
	fb := FallbackProxyURL()
	if !strings.Contains(fb, "_session-") || !strings.Contains(fb, "_ttl-10@thehub.proxy-cheap.com:8080") {
		t.Fatalf("FallbackProxyURL = %q, want sticky proxy-cheap URL", fb)
	}
}
