package telegram

import "testing"

func TestDeliveryFollowsTelegramUploadLimits(t *testing.T) {
	const base = "https://saveit.example"
	cases := []struct {
		name    string
		size    int64
		baseURL string
		want    delivery
	}{
		{"clip.mp4", 50_000_000, base, sendVideo},
		{"CLIP.MP4", 1_000, base, sendVideo},
		{"clip.gif", 4_000_000, base, sendAnimation},
		{"clip.gif", 50_000_001, base, sendLink},
		{"clip.mp4", 50_000_001, base, sendLink},
		{"clip.mp4", 50_000_001, "", tooBig},
		{"song.m4a", 4_000_000, base, sendAudio},
		{"song.mp3", 4_000_000, base, sendAudio},
		{"photo.jpg", 10_000_000, base, sendPhoto},
		{"photo.png", 10_000_001, base, sendDocument}, // over sendPhoto's 10 MB limit
		{"photo.webp", 2_000_000, base, sendDocument}, // Telegram sendPhoto rejects .webp
		{"clip.webm", 1_000_000, base, sendDocument},  // only MP4 plays inline
		{"photos.zip", 30_000_000, base, sendDocument},
		{"photos.zip", 60_000_000, "", tooBig},
	}
	for _, c := range cases {
		if got := deliveryFor(c.name, c.size, c.baseURL); got != c.want {
			t.Errorf("deliveryFor(%q, %d, %q) = %v, want %v", c.name, c.size, c.baseURL, got, c.want)
		}
	}
}
