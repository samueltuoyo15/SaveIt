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
	t.Setenv("DATAIMPULSE_PROXY_URL", "http://u:p@proxy.local:823")

	direct := DownloadArgs("https://x.com/u/status/1", "best", "/tmp/out.%(ext)s", false)
	if slices.Contains(direct, "--proxy") {
		t.Fatalf("direct DownloadArgs must not contain --proxy: %v", direct)
	}

	proxied := DownloadArgs("https://www.youtube.com/watch?v=1", "best", "/tmp/out.%(ext)s", true)
	if !slices.Contains(proxied, "--proxy") {
		t.Fatalf("proxied DownloadArgs must contain --proxy: %v", proxied)
	}
}
