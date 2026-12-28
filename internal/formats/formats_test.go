package formats

import (
	"encoding/json"
	"errors"
	"strings"
	"testing"

	"Saveit/internal/gallerydl"
)

func TestParseInfoOneOptionPerHeight(t *testing.T) {
	raw := map[string]any{
		"id": "x", "title": "T",
		"formats": []map[string]any{
			{"format_id": "137", "ext": "mp4", "height": 1080, "vcodec": "avc1.640028", "acodec": "none", "tbr": 4000, "protocol": "https", "filesize": 1000},
			{"format_id": "312", "ext": "mp4", "height": 1080, "vcodec": "avc1.64002a", "acodec": "none", "tbr": 7957, "protocol": "m3u8_native"},
			{"format_id": "248", "ext": "webm", "height": 1080, "vcodec": "vp9", "acodec": "none", "tbr": 3000},
			{"format_id": "399", "ext": "mp4", "height": 1080, "vcodec": "av01.0.08M.08", "acodec": "none", "tbr": 2000},
			{"format_id": "313", "ext": "webm", "height": 2160, "vcodec": "vp9", "acodec": "none", "tbr": 20000},
			{"format_id": "401", "ext": "mp4", "height": 2160, "vcodec": "av01.0.12M.08", "acodec": "none", "tbr": 15000},
			{"format_id": "18", "ext": "mp4", "height": 360, "vcodec": "avc1.42001E", "acodec": "mp4a.40.2", "tbr": 500},
			{"format_id": "134", "ext": "mp4", "height": 360, "vcodec": "avc1.4d401e", "acodec": "none", "tbr": 700},
			{"format_id": "140-drc", "ext": "m4a", "vcodec": "none", "acodec": "mp4a.40.2", "abr": 129},
			{"format_id": "140", "ext": "m4a", "vcodec": "none", "acodec": "mp4a.40.2", "abr": 129, "filesize": 500},
			{"format_id": "251", "ext": "webm", "vcodec": "none", "acodec": "opus", "abr": 138},
		},
	}
	data, _ := json.Marshal(raw)
	info, err := ParseInfo(data)
	if err != nil {
		t.Fatal(err)
	}

	got := map[int]string{}
	videos := 0
	for _, f := range info.Formats {
		if !f.HasVideo {
			continue
		}
		videos++
		if prev, dup := got[f.Height]; dup {
			t.Fatalf("duplicate %dp: %s and %s", f.Height, prev, f.FormatID)
		}
		got[f.Height] = f.FormatID
	}
	want := map[int]string{
		2160: "313+140", // VP9 beats AV1 for compatibility
		1080: "137+140", // H.264 beats VP9/AV1; plain file beats the HLS stream
		360:  "134+140", // higher bitrate H.264 wins over the progressive one
	}
	if videos != len(want) {
		t.Fatalf("want %d video options, got %d: %+v", len(want), videos, info.Formats)
	}
	for h, id := range want {
		if got[h] != id {
			t.Errorf("%dp: want %s, got %s", h, id, got[h])
		}
	}
	for _, f := range info.Formats {
		if strings.HasSuffix(f.FormatID, "-drc") {
			t.Errorf("DRC track should not be chosen: %s", f.FormatID)
		}
	}
	for _, f := range info.Formats {
		if f.Height == 1080 && f.Filesize != 1500 {
			t.Errorf("1080p size should be video+audio=1500, got %d", f.Filesize)
		}
		if f.Height == 2160 && f.Filesize != 0 {
			t.Errorf("unknown video size must not show the audio size, got %d", f.Filesize)
		}
	}
	if info.Formats[0].Height != 2160 {
		t.Errorf("formats should be sorted highest first")
	}
}

func TestCleanTitle(t *testing.T) {
	tests := []struct {
		title  string
		author string
		want   string
	}{
		{
			title:  "288K views · 19K reactions | What each layer is actually doing ↓ 1️⃣ Raw This is just you talking. | Kienobi",
			author: "Kienobi",
			want:   "What each layer is actually doing",
		},
		{
			title:  "Weekend side project: https://saveit.pxxl.pro | Samuel Tuoyo",
			author: "Samuel Tuoyo",
			want:   "Weekend side project: https://saveit.pxxl.pro",
		},
		{
			title:  "Programming Legends Are at War Over AI",
			author: "MeshPit",
			want:   "Programming Legends Are at War Over AI",
		},
		{
			title:  "",
			author: "",
			want:   "video",
		},
	}

	for _, tt := range tests {
		got := cleanTitle(tt.title, tt.author)
		if got != tt.want {
			t.Errorf("cleanTitle(%q, %q) = %q; want %q", tt.title, tt.author, got, tt.want)
		}
	}
}

func TestParseTwitterFormats(t *testing.T) {
	// Twitter/X formats where vcodec and acodec are null on progressive MP4s
	raw := map[string]any{
		"id": "2124971768184233984", "title": "GeekPark video",
		"formats": []map[string]any{
			{"format_id": "hls-audio-32000-Audio", "ext": "mp4", "vcodec": "none", "acodec": nil, "protocol": "m3u8_native"},
			{"format_id": "hls-audio-128000-Audio", "ext": "mp4", "vcodec": "none", "acodec": nil, "protocol": "m3u8_native", "abr": 128},
			{"format_id": "http-632", "ext": "mp4", "height": 538, "vcodec": nil, "acodec": nil, "tbr": 632, "protocol": "https"},
			{"format_id": "hls-256", "ext": "mp4", "height": 538, "vcodec": "avc1.4D401F", "acodec": "none", "tbr": 257, "protocol": "m3u8_native"},
			{"format_id": "http-950", "ext": "mp4", "height": 808, "vcodec": nil, "acodec": nil, "tbr": 950, "protocol": "https"},
			{"format_id": "hls-486", "ext": "mp4", "height": 808, "vcodec": "avc1.4D401F", "acodec": "none", "tbr": 486, "protocol": "m3u8_native"},
			{"format_id": "http-2176", "ext": "mp4", "height": 1212, "vcodec": nil, "acodec": nil, "tbr": 2176, "protocol": "https"},
			{"format_id": "hls-987", "ext": "mp4", "height": 1212, "vcodec": "avc1.640020", "acodec": "none", "tbr": 987, "protocol": "m3u8_native"},
			{"format_id": "http-10368", "ext": "mp4", "height": 2222, "vcodec": nil, "acodec": nil, "tbr": 10368, "protocol": "https"},
			{"format_id": "hls-5718", "ext": "mp4", "height": 2222, "vcodec": "avc1.640033", "acodec": "none", "tbr": 5719, "protocol": "m3u8_native"},
		},
	}
	data, _ := json.Marshal(raw)
	info, err := ParseInfo(data)
	if err != nil {
		t.Fatal(err)
	}

	// Verify that the progressive MP4 formats (with audio) are chosen over the video-only HLS streams
	expected := map[int]string{
		2222: "http-10368",
		1212: "http-2176",
		808:  "http-950",
		538:  "http-632",
	}

	foundVideos := 0
	for _, f := range info.Formats {
		if !f.HasVideo {
			continue
		}
		foundVideos++
		expID, ok := expected[f.Height]
		if !ok {
			t.Errorf("unexpected height %d: %s", f.Height, f.FormatID)
			continue
		}
		if f.FormatID != expID {
			t.Errorf("height %d: got format %s, want %s", f.Height, f.FormatID, expID)
		}
		if !f.HasAudio {
			t.Errorf("format %s at height %d should have audio", f.FormatID, f.Height)
		}
	}

	if foundVideos != len(expected) {
		t.Fatalf("expected %d video formats, got %d", len(expected), foundVideos)
	}
}

func TestParseGallery(t *testing.T) {
	g := &gallerydl.GalleryInfo{
		Title:     "Sunset photos",
		Author:    "photographer",
		Thumbnail: "https://example.com/p1.jpg",
		URL:       "https://x.com/photo/123",
		Photos: []gallerydl.PhotoItem{
			{Index: 1, URL: "https://example.com/p1.jpg", Ext: "jpg", Width: 1920, Height: 1080},
			{Index: 2, URL: "https://example.com/p2.jpg", Ext: "png", Width: 1920, Height: 1080},
		},
	}

	info := ParseGallery(g)
	if info == nil {
		t.Fatal("expected non-nil VideoInfo")
	}

	if !info.IsGallery || info.PhotoCount != 2 {
		t.Errorf("expected gallery with 2 photos, got IsGallery=%v, PhotoCount=%d", info.IsGallery, info.PhotoCount)
	}

	// Should have All Photos (ZIP) + 2 photos = 3 formats
	if len(info.Formats) != 3 {
		t.Fatalf("expected 3 formats, got %d", len(info.Formats))
	}

	if info.Formats[0].FormatID != "photo-all-zip" {
		t.Errorf("first format should be photo-all-zip, got %s", info.Formats[0].FormatID)
	}

	if info.Formats[1].FormatID != "photo-1" || !info.Formats[1].HasPhoto {
		t.Errorf("second format should be photo-1 with HasPhoto=true")
	}
}

func TestParseLinkedInUnknownHeight(t *testing.T) {
	raw := map[string]any{
		"id": "7016901149999955968", "title": "LinkedIn Video",
		"formats": []map[string]any{
			{"format_id": "0", "ext": "mp4", "protocol": "https", "width": nil, "height": nil, "vcodec": nil, "acodec": nil, "tbr": 900.2},
			{"format_id": "1", "ext": "mp4", "protocol": "https", "width": nil, "height": nil, "vcodec": nil, "acodec": nil, "tbr": 1164.0},
		},
	}
	data, _ := json.Marshal(raw)
	info, err := ParseInfo(data)
	if err != nil {
		t.Fatal(err)
	}
	if len(info.Formats) != 1 {
		t.Fatalf("expected 1 best fallback format, got %d: %+v", len(info.Formats), info.Formats)
	}
	if info.Formats[0].FormatID != "1" || !info.Formats[0].HasVideo || !info.Formats[0].HasAudio {
		t.Errorf("expected highest-bitrate format 1 with video+audio, got %+v", info.Formats[0])
	}
}

func TestParseInfoBlocksActiveLiveStream(t *testing.T) {
	livePayload, _ := json.Marshal(map[string]any{
		"id": "live1", "title": "Ongoing Stream", "is_live": true, "live_status": "is_live",
		"formats": []map[string]any{
			{"format_id": "95", "ext": "mp4", "height": 720, "vcodec": "avc1", "acodec": "mp4a"},
		},
	})
	if _, err := ParseInfo(livePayload); !errors.Is(err, ErrLiveStream) {
		t.Fatalf("expected ErrLiveStream for active live stream, got %v", err)
	}

	vodPayload, _ := json.Marshal(map[string]any{
		"id": "vod1", "title": "Finished Stream", "is_live": false, "live_status": "was_live",
		"formats": []map[string]any{
			{"format_id": "22", "ext": "mp4", "height": 720, "vcodec": "avc1", "acodec": "mp4a"},
		},
	})
	if info, err := ParseInfo(vodPayload); err != nil || len(info.Formats) == 0 {
		t.Fatalf("expected finished was_live stream to succeed, got err=%v info=%+v", err, info)
	}
}

func TestParseInfoSubtitlesPreferHumanAndCap(t *testing.T) {
	human := map[string]any{}
	for _, lang := range []string{"de", "fr", "en", "es", "it", "ja", "ko", "ru", "pt", "nl", "pl", "sv", "da", "tr"} {
		human[lang] = []map[string]any{{"ext": "vtt"}}
	}
	raw := map[string]any{
		"id": "x", "title": "T", "language": "es",
		"formats": []map[string]any{
			{"format_id": "18", "ext": "mp4", "height": 360, "vcodec": "avc1", "acodec": "mp4a.40.2"},
		},
		"subtitles": human,
		"automatic_captions": map[string]any{
			"en": []map[string]any{{"ext": "vtt"}},
		},
	}
	data, _ := json.Marshal(raw)
	info, err := ParseInfo(data)
	if err != nil {
		t.Fatal(err)
	}

	if len(info.Subtitles) != maxHumanSubtitles {
		t.Fatalf("got %d subtitles, want %d", len(info.Subtitles), maxHumanSubtitles)
	}
	if info.Subtitles[0].Lang != "es" {
		t.Errorf("original language must come first, got %q", info.Subtitles[0].Lang)
	}
	if info.Subtitles[1].Lang != "en" {
		t.Errorf("English must come second, got %q", info.Subtitles[1].Lang)
	}
	if info.Subtitles[0].FormatID != "subs-es" {
		t.Errorf("format id = %q, want subs-es", info.Subtitles[0].FormatID)
	}
	for _, s := range info.Subtitles {
		if s.Auto {
			t.Errorf("%q must not be auto when human captions exist", s.Lang)
		}
	}
}

func TestParseInfoAutoCaptionsFallback(t *testing.T) {
	raw := map[string]any{
		"id": "x", "title": "T", "language": "pt-BR",
		"formats": []map[string]any{
			{"format_id": "18", "ext": "mp4", "height": 360, "vcodec": "avc1", "acodec": "mp4a.40.2"},
		},
		"automatic_captions": map[string]any{
			"pt-BR": []map[string]any{{"ext": "vtt"}},
			"en":    []map[string]any{{"ext": "vtt"}},
			"es":    []map[string]any{{"ext": "vtt"}},
			"ja":    []map[string]any{{"ext": "vtt"}},
			"zz":    []map[string]any{{"ext": "vtt"}},
		},
	}
	data, _ := json.Marshal(raw)
	info, err := ParseInfo(data)
	if err != nil {
		t.Fatal(err)
	}

	if len(info.Subtitles) != 4 {
		t.Fatalf("got %d auto subtitles, want 4: %+v", len(info.Subtitles), info.Subtitles)
	}
	if info.Subtitles[0].Lang != "pt-BR" || !info.Subtitles[0].Auto {
		t.Errorf("original language must lead and be marked auto: %+v", info.Subtitles[0])
	}
	if info.Subtitles[0].FormatID != "subs-auto-pt-BR" {
		t.Errorf("format id = %q, want subs-auto-pt-BR", info.Subtitles[0].FormatID)
	}
	for _, s := range info.Subtitles {
		if s.Lang == "zz" {
			t.Error("languages outside the fallback list must be skipped")
		}
	}
}

func TestParseInfoSkipsLiveChatSubtitles(t *testing.T) {
	raw := map[string]any{
		"id": "x", "title": "T",
		"formats": []map[string]any{
			{"format_id": "18", "ext": "mp4", "height": 360, "vcodec": "avc1", "acodec": "mp4a.40.2"},
		},
		"subtitles": map[string]any{
			"live_chat": []map[string]any{{"ext": "json"}},
			"en":        []map[string]any{{"ext": "vtt", "name": "English"}},
		},
	}
	data, _ := json.Marshal(raw)
	info, err := ParseInfo(data)
	if err != nil {
		t.Fatal(err)
	}
	if len(info.Subtitles) != 1 || info.Subtitles[0].Lang != "en" {
		t.Fatalf("live chat is not a caption track: %+v", info.Subtitles)
	}
	if info.Subtitles[0].Label != "English" {
		t.Errorf("label = %q, want the site's track name", info.Subtitles[0].Label)
	}
}

func TestParseSubtitleFormat(t *testing.T) {
	cases := []struct {
		in   string
		lang string
		auto bool
		ok   bool
	}{
		{"subs-en", "en", false, true},
		{"subs-auto-en", "en", true, true},
		{"subs-pt-BR", "pt-BR", false, true},
		{"subs-", "", false, false},
		{"subs-auto-", "", false, false},
		{"subs-../../etc", "", false, false},
		{"22", "", false, false},
		{"photo-1", "", false, false},
	}
	for _, tc := range cases {
		lang, auto, ok := ParseSubtitleFormat(tc.in)
		if lang != tc.lang || auto != tc.auto || ok != tc.ok {
			t.Errorf("ParseSubtitleFormat(%q) = (%q, %v, %v), want (%q, %v, %v)",
				tc.in, lang, auto, ok, tc.lang, tc.auto, tc.ok)
		}
	}
}

func TestParseInfoDuration(t *testing.T) {
	raw := map[string]any{
		"id": "x", "title": "T", "duration": 212.6,
		"formats": []map[string]any{
			{"format_id": "18", "ext": "mp4", "height": 360, "vcodec": "avc1", "acodec": "mp4a.40.2"},
		},
	}
	data, _ := json.Marshal(raw)
	info, err := ParseInfo(data)
	if err != nil {
		t.Fatal(err)
	}
	if info.Duration != 213 {
		t.Errorf("duration = %d, want 213", info.Duration)
	}
}

func TestParseInfoPrefersOriginalAudioOverDubbed(t *testing.T) {
	raw := map[string]any{
		"id": "wbW_tl9NgUc", "title": "Debt Podcast", "language": "en-US",
		"formats": []map[string]any{
			{"format_id": "137", "ext": "mp4", "protocol": "https", "height": 1080, "vcodec": "avc1", "acodec": "none", "tbr": 2500},
			{"format_id": "140-1", "ext": "m4a", "protocol": "https", "vcodec": "none", "acodec": "mp4a.40.2", "abr": 130.5, "tbr": 130.5, "language": "es-US", "language_preference": -1, "format_note": "Spanish (US), medium"},
			{"format_id": "140-6", "ext": "m4a", "protocol": "https", "vcodec": "none", "acodec": "mp4a.40.2", "abr": 129.4, "tbr": 129.4, "language": "en-US", "language_preference": 10, "format_note": "English (US) original (default), medium"},
			{"format_id": "234-6", "ext": "mp4", "protocol": "m3u8_native", "vcodec": "none", "acodec": "mp4a.40.2", "language": "en-US", "language_preference": 10, "format_note": "American English - original (original)"},
		},
	}
	data, _ := json.Marshal(raw)
	info, err := ParseInfo(data)
	if err != nil {
		t.Fatal(err)
	}
	if len(info.Formats) < 2 {
		t.Fatalf("expected video + audio formats, got %+v", info.Formats)
	}
	if info.Formats[0].FormatID != "137+140-6" {
		t.Errorf("video merged format = %q, want 137+140-6 (original English audio)", info.Formats[0].FormatID)
	}
	found := false
	for _, f := range info.Formats {
		if f.FormatID == "140-6" {
			found = true
		}
	}
	if !found {
		t.Errorf("audio-only format 140-6 (original English audio) missing: %+v", info.Formats)
	}
}

func TestParseAudioConvertFormat(t *testing.T) {
	cases := []struct {
		in   string
		want string
		ok   bool
	}{
		{AudioMP3Format, "mp3", true},
		{AudioM4AFormat, "m4a", true},
		{"audio-mp3-251", "", false},
		{"251", "", false},
		{"subs-en", "", false},
		{"", "", false},
	}
	for _, tc := range cases {
		got, ok := ParseAudioConvertFormat(tc.in)
		if got != tc.want || ok != tc.ok {
			t.Errorf("ParseAudioConvertFormat(%q) = (%q, %v), want (%q, %v)", tc.in, got, ok, tc.want, tc.ok)
		}
	}
}

func audioConversionInfo(t *testing.T, formats []map[string]any) []Format {
	t.Helper()
	data, err := json.Marshal(map[string]any{
		"id": "x", "title": "Song", "formats": formats,
	})
	if err != nil {
		t.Fatal(err)
	}
	info, err := ParseInfo(data)
	if err != nil {
		t.Fatal(err)
	}
	return info.Formats
}

func audioIDs(list []Format) []string {
	var ids []string
	for _, f := range list {
		if f.HasAudio && !f.HasVideo {
			ids = append(ids, f.FormatID)
		}
	}
	return ids
}

func TestParseInfoAudioConversions(t *testing.T) {
	video := map[string]any{"format_id": "137", "ext": "mp4", "protocol": "https", "height": 1080, "vcodec": "avc1", "acodec": "none", "tbr": 2500}
	m4a := map[string]any{"format_id": "140", "ext": "m4a", "protocol": "https", "vcodec": "none", "acodec": "mp4a.40.2", "abr": 129}
	webm := map[string]any{"format_id": "251", "ext": "webm", "protocol": "https", "vcodec": "none", "acodec": "opus", "abr": 156}
	mp3 := map[string]any{"format_id": "mp3-native", "ext": "mp3", "protocol": "https", "vcodec": "none", "acodec": "mp3", "abr": 128}
	combined := map[string]any{"format_id": "18", "ext": "mp4", "protocol": "https", "height": 360, "vcodec": "avc1", "acodec": "mp4a.40.2", "tbr": 500}

	cases := []struct {
		name string
		raw  []map[string]any
		want []string // audio-only ids, in order
	}{
		{"m4a and webm sources: MP3 conversion only", []map[string]any{video, m4a, webm}, []string{AudioMP3Format, "140", "251"}},
		{"opus only: MP3 and M4A conversions", []map[string]any{video, webm}, []string{AudioMP3Format, AudioM4AFormat, "251"}},
		{"native MP3 source: M4A conversion only", []map[string]any{mp3}, []string{AudioM4AFormat, "mp3-native"}},
		{"no audio-only streams: no conversions", []map[string]any{combined}, nil},
		{"video only: no conversions", []map[string]any{video}, nil},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			got := audioIDs(audioConversionInfo(t, tc.raw))
			if strings.Join(got, ",") != strings.Join(tc.want, ",") {
				t.Fatalf("audio formats = %v, want %v", got, tc.want)
			}
			for _, f := range audioConversionInfo(t, tc.raw) {
				if !strings.HasPrefix(f.FormatID, "audio-") {
					continue
				}
				if f.Ext != strings.TrimPrefix(f.FormatID, "audio-") || !f.HasAudio || f.HasVideo || f.Filesize != 0 {
					t.Errorf("converted format has wrong fields: %+v", f)
				}
				if f.Label != strings.ToUpper(f.Ext)+" (converted)" {
					t.Errorf("label = %q", f.Label)
				}
			}
		})
	}
}

func TestPortraitVideoResolutionUsesShortEdge(t *testing.T) {
	raw := map[string]any{
		"id": "reel1", "title": "Vertical Reel",
		"formats": []map[string]any{
			{"format_id": "v1080", "ext": "mp4", "protocol": "https", "width": 1080, "height": 1920, "vcodec": "avc1", "acodec": "mp4a"},
			{"format_id": "v720", "ext": "mp4", "protocol": "https", "width": 720, "height": 1280, "vcodec": "avc1", "acodec": "mp4a"},
		},
	}
	data, _ := json.Marshal(raw)
	info, err := ParseInfo(data)
	if err != nil {
		t.Fatal(err)
	}
	if len(info.Formats) < 2 {
		t.Fatalf("expected 2 formats, got %+v", info.Formats)
	}
	if info.Formats[0].Label != "1080p MP4" || info.Formats[0].Width != 1080 || info.Formats[0].Height != 1920 {
		t.Errorf("portrait 1080x1920 got %+v, want Label='1080p MP4' Width=1080 Height=1920", info.Formats[0])
	}
	if info.Formats[1].Label != "720p MP4" {
		t.Errorf("portrait 720x1280 got label %q, want '720p MP4'", info.Formats[1].Label)
	}
}

func TestPickPreviewStreamPrefersPlayableH264WithAudio(t *testing.T) {
	tiktokRaw, _ := json.Marshal(map[string]any{
		"id": "tt1",
		"formats": []map[string]any{
			{
				"format_id": "h264_540p", "ext": "mp4", "protocol": "https",
				"width": 576, "height": 1024, "vcodec": "h264", "acodec": "aac",
				"url":          "https://cdn.example/h264.mp4",
				"http_headers": map[string]string{"Referer": "https://www.tiktok.com/", "User-Agent": "TestUA"},
				"cookies":      `ttwid=abc; Domain=.tiktok.com; Path=/; Secure; tt_chain_token="xyz"; Expires=1999999999`,
			},
			{
				"format_id": "bytevc1_1080p", "ext": "mp4", "protocol": "https",
				"width": 1080, "height": 1920, "vcodec": "h265", "acodec": "aac",
				"url": "https://cdn.example/hevc.mp4",
			},
		},
	})
	ps := PickPreviewStream(tiktokRaw)
	if ps == nil || ps.URL != "https://cdn.example/h264.mp4" {
		t.Fatalf("expected H.264 preview stream, got %+v", ps)
	}
	if got := ps.Headers["Cookie"]; got != `ttwid=abc; tt_chain_token="xyz"` {
		t.Errorf("Cookie header = %q, want cleaned cookies", got)
	}
	if ps.Headers["Referer"] != "https://www.tiktok.com/" {
		t.Errorf("Referer = %q", ps.Headers["Referer"])
	}

	igRaw, _ := json.Marshal(map[string]any{
		"id": "ig1",
		"formats": []map[string]any{
			{"format_id": "dash-a", "ext": "m4a", "protocol": "https", "vcodec": "none", "acodec": "mp4a.40.5", "url": "https://cdn.example/a.m4a"},
			{"format_id": "1", "ext": "mp4", "protocol": "https", "url": "https://cdn.example/prog.mp4"},
			{"format_id": "dash-v", "ext": "mp4", "protocol": "https", "width": 1080, "height": 1920, "vcodec": "vp09.00", "acodec": "none", "url": "https://cdn.example/v.mp4"},
		},
	})
	igPS := PickPreviewStream(igRaw)
	if igPS == nil || igPS.URL != "https://cdn.example/prog.mp4" {
		t.Fatalf("expected progressive MP4 with audio over video-only VP9 DASH, got %+v", igPS)
	}
}
