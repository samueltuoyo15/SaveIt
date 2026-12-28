package formats

import (
	"encoding/json"
	"strings"
)

// PreviewStream describes a direct progressive media stream and the request
// headers needed to play it through /api/preview in an HTML5 <video> element.
type PreviewStream struct {
	URL     string            `json:"url"`
	Headers map[string]string `json:"headers,omitempty"`
	Ext     string            `json:"ext,omitempty"`
}

type rawPreviewFormat struct {
	rawFormat
	URL         string            `json:"url"`
	HTTPHeaders map[string]string `json:"http_headers"`
	Cookies     string            `json:"cookies"`
}

type rawPreviewInfo struct {
	IsLive      bool               `json:"is_live"`
	LiveStatus  string             `json:"live_status"`
	URL         string             `json:"url"`
	Ext         string             `json:"ext"`
	HTTPHeaders map[string]string  `json:"http_headers"`
	Cookies     string             `json:"cookies"`
	Formats     []rawPreviewFormat `json:"formats"`
}

// PickPreviewStream chooses the most browser-compatible progressive HTTP(S)
// video stream from yt-dlp JSON metadata so non-YouTube videos can be played
// and scrubbed directly in the clip UI.
func PickPreviewStream(data []byte) *PreviewStream {
	var raw rawPreviewInfo
	if err := json.Unmarshal(data, &raw); err != nil {
		return nil
	}
	if raw.IsLive || raw.LiveStatus == "is_live" {
		return nil
	}

	var best *rawPreviewFormat
	bestScore := -1
	for i := range raw.Formats {
		f := &raw.Formats[i]
		score := previewScore(f)
		if score > bestScore {
			bestScore = score
			best = f
		}
	}

	if best != nil && bestScore >= 0 {
		headers := buildPreviewHeaders(best.HTTPHeaders, raw.HTTPHeaders, best.Cookies, raw.Cookies)
		return &PreviewStream{URL: best.URL, Headers: headers, Ext: strings.ToLower(best.Ext)}
	}

	if strings.HasPrefix(raw.URL, "http://") || strings.HasPrefix(raw.URL, "https://") {
		headers := buildPreviewHeaders(raw.HTTPHeaders, nil, raw.Cookies, "")
		return &PreviewStream{URL: raw.URL, Headers: headers, Ext: strings.ToLower(raw.Ext)}
	}
	return nil
}

func previewScore(f *rawPreviewFormat) int {
	if !strings.HasPrefix(f.URL, "http://") && !strings.HasPrefix(f.URL, "https://") {
		return -1
	}
	if isStream(f.rawFormat) || f.Vcodec == "none" {
		return -1
	}
	ext := strings.ToLower(f.Ext)
	if ext == "m4a" || ext == "mp3" || ext == "opus" || ext == "ogg" || ext == "wav" {
		return -1
	}

	// Unknown-dimension progressive MP4s (e.g. Instagram format "1"/"3" and
	// LinkedIn format "1") are combined H.264+AAC files even when vcodec/height
	// are omitted in yt-dlp's unprobed metadata.
	unknownMP4 := ext == "mp4" && f.Vcodec == "" && f.Height <= 0 && f.Acodec != "none"
	hv := hasVideo(f.rawFormat) || unknownMP4
	if !hv {
		return -1
	}
	ha := hasAudio(f.rawFormat) || unknownMP4

	score := 0
	if ha {
		score += 1000 // strongly prefer combined video+audio so preview has sound
	}
	if ext == "mp4" {
		score += 300
	} else if ext == "webm" {
		score += 150
	}

	vc := strings.ToLower(f.Vcodec)
	switch {
	case strings.HasPrefix(vc, "avc"), strings.HasPrefix(vc, "h264"), vc == "" && ext == "mp4":
		score += 400 // plays in every browser (Chrome, Safari, Firefox, iOS, Android)
	case strings.HasPrefix(vc, "vp9"), strings.HasPrefix(vc, "vp09"), strings.HasPrefix(vc, "vp8"):
		score += 150
	case strings.HasPrefix(vc, "av01"), strings.HasPrefix(vc, "av1"):
		score += 100
	default:
		// HEVC (h265/bytevc1) lacks decoding on many desktop browsers, keep below H.264.
		score += 50
	}

	h := resHeight(f.Width, f.Height)
	switch {
	case h >= 360 && h <= 720:
		score += 80 // fast startup and scrubbing without buffering 4K
	case h > 720 && h <= 1080:
		score += 60
	case h == 0:
		score += 50
	case h > 0 && h < 360:
		score += 30
	default:
		score += 10
	}
	return score
}

func buildPreviewHeaders(primary, fallback map[string]string, cookies, fallbackCookies string) map[string]string {
	out := map[string]string{}
	src := primary
	if len(src) == 0 {
		src = fallback
	}
	for _, k := range []string{"User-Agent", "Referer", "Origin", "Accept-Language"} {
		for hk, hv := range src {
			if strings.EqualFold(hk, k) && strings.TrimSpace(hv) != "" {
				out[k] = hv
				break
			}
		}
	}
	rawCookies := cookies
	if rawCookies == "" {
		rawCookies = fallbackCookies
	}
	if c := cleanCookieHeader(rawCookies); c != "" {
		out["Cookie"] = c
	}
	if len(out) == 0 {
		return nil
	}
	return out
}

func cleanCookieHeader(raw string) string {
	if strings.TrimSpace(raw) == "" {
		return ""
	}
	var pairs []string
	for _, part := range strings.Split(raw, ";") {
		part = strings.TrimSpace(part)
		if part == "" {
			continue
		}
		name, _, hasEq := strings.Cut(part, "=")
		if !hasEq {
			continue
		}
		switch strings.ToLower(strings.TrimSpace(name)) {
		case "domain", "path", "expires", "max-age", "samesite", "version", "comment", "priority":
			continue
		}
		pairs = append(pairs, part)
	}
	return strings.Join(pairs, "; ")
}
