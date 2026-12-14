package ytdlp

import (
	"slices"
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
	t.Setenv("YTDLP_PROXY_URL", "http://u:p@proxy.local:823")

	direct := DownloadArgs(DownloadOpts{URL: "https://x.com/u/status/1", FormatID: "best", OutTemplate: "/tmp/out.%(ext)s"})
	if slices.Contains(direct, "--proxy") {
		t.Fatalf("direct DownloadArgs must not contain --proxy: %v", direct)
	}

	proxied := DownloadArgs(DownloadOpts{URL: "https://www.youtube.com/watch?v=1", FormatID: "best", OutTemplate: "/tmp/out.%(ext)s", UseProxy: true})
	if !slices.Contains(proxied, "--proxy") {
		t.Fatalf("proxied DownloadArgs must contain --proxy: %v", proxied)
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
