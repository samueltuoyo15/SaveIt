package formats

import (
	"encoding/json"
	"errors"
	"fmt"
	"math"
	"regexp"
	"sort"
	"strings"

	"Saveit/internal/gallerydl"
)

// ErrLiveStream is returned when yt-dlp metadata indicates an active livestream.
var ErrLiveStream = errors.New("Livestreams can't be downloaded while they are live. Try again after the stream ends.")

type rawFormat struct {
	FormatID           string  `json:"format_id"`
	Ext                string  `json:"ext"`
	Protocol           string  `json:"protocol"`
	Width              int     `json:"width"`
	Height             int     `json:"height"`
	Acodec             string  `json:"acodec"`
	Vcodec             string  `json:"vcodec"`
	ABR                float64 `json:"abr"`
	TBR                float64 `json:"tbr"`
	Filesize           int64   `json:"filesize"`
	FilesizeApprox     int64   `json:"filesize_approx"`
	Language           string  `json:"language"`
	LanguagePreference int     `json:"language_preference"`
	FormatNote         string  `json:"format_note"`
}

type rawCaption struct {
	Ext  string `json:"ext"`
	Name string `json:"name"`
}

type rawInfo struct {
	ID                string                  `json:"id"`
	Title             string                  `json:"title"`
	Uploader          string                  `json:"uploader"`
	Thumbnail         string                  `json:"thumbnail"`
	WebpageURL        string                  `json:"webpage_url"`
	IsLive            bool                    `json:"is_live"`
	LiveStatus        string                  `json:"live_status"`
	Language          string                  `json:"language"`
	Duration          float64                 `json:"duration"`
	Formats           []rawFormat             `json:"formats"`
	Subtitles         map[string][]rawCaption `json:"subtitles"`
	AutomaticCaptions map[string][]rawCaption `json:"automatic_captions"`
}

type Format struct {
	FormatID       string `json:"format_id"`
	Label          string `json:"label"`
	Ext            string `json:"ext"`
	Width          int    `json:"width,omitempty"`
	Height         int    `json:"height"`
	Filesize       int64  `json:"filesize"`
	FilesizeApprox bool   `json:"filesize_approx"`
	HasVideo       bool   `json:"has_video"`
	HasAudio       bool   `json:"has_audio"`
	HasPhoto       bool   `json:"has_photo"`
	PhotoURL       string `json:"photo_url,omitempty"`
}

// Subtitle is one caption track. FormatID is what POST /api/download expects
// ("subs-en" for human captions, "subs-auto-en" for machine transcripts).
type Subtitle struct {
	Lang     string `json:"lang"`
	Label    string `json:"label"`
	FormatID string `json:"format_id"`
	Auto     bool   `json:"auto,omitempty"`
}

type VideoInfo struct {
	ID         string     `json:"id"`
	Title      string     `json:"title"`
	Author     string     `json:"author"`
	Thumbnail  string     `json:"thumbnail"`
	URL        string     `json:"url"`
	Duration   int        `json:"duration,omitempty"` // seconds, 0 when unknown
	Formats    []Format   `json:"formats"`
	Subtitles  []Subtitle `json:"subtitles,omitempty"`
	IsGallery  bool       `json:"is_gallery,omitempty"`
	PhotoCount int        `json:"photo_count,omitempty"`
}

// resHeight returns the standard resolution tier (short edge when portrait,
// so 1080x1920 vertical videos label as 1080p rather than 1920p/2K).
func resHeight(width, height int) int {
	if width > 0 && height > 0 && width < height {
		return width
	}
	return height
}

func hasVideo(f rawFormat) bool {
	if f.Vcodec == "none" {
		return false
	}
	if f.Vcodec != "" {
		return true
	}
	return f.Height > 0 || f.Width > 0
}

func hasAudio(f rawFormat) bool {
	if f.Acodec == "none" {
		return false
	}
	if f.Acodec != "" {
		return true
	}
	// When acodec is not probed (null/empty):
	// 1. Audio-only tracks without video dimensions
	if (f.Vcodec == "none" || f.Height <= 0) && (strings.Contains(strings.ToLower(f.FormatID), "audio") || f.Ext == "m4a" || f.Ext == "mp3" || f.Ext == "opus") {
		return true
	}
	// 2. Direct progressive http/https files with dimensions typically contain audio
	if (f.Height > 0 || f.Width > 0) && !isStream(f) {
		return true
	}
	return false
}

func extFamily(ext string) string {
	switch ext {
	case "mp4", "m4a", "m4v":
		return "mp4"
	case "webm":
		return "webm"
	default:
		return ext
	}
}

func effectiveSize(filesize, approx int64) (int64, bool) {
	if filesize > 0 {
		return filesize, false
	}
	if approx > 0 {
		return approx, true
	}
	return 0, true
}

func fmtSize(bytes int64, approx bool) string {
	prefix := ""
	if approx {
		prefix = "~"
	}
	const mb = 1024 * 1024
	const gb = 1024 * mb
	switch {
	case bytes >= gb:
		return fmt.Sprintf("%s%.1f GB", prefix, float64(bytes)/float64(gb))
	case bytes >= mb:
		return fmt.Sprintf("%s%.0f MB", prefix, float64(bytes)/float64(mb))
	default:
		return fmt.Sprintf("%s%.0f KB", prefix, float64(bytes)/1024)
	}
}

// codecRank orders video codecs by how widely they play: H.264 works on
// everything, VP9 on most devices, AV1 lacks hardware decoding on many phones.
func codecRank(vcodec, ext string) int {
	v := strings.ToLower(vcodec)
	switch {
	case strings.HasPrefix(v, "avc"), strings.HasPrefix(v, "h264"):
		return 0
	case strings.HasPrefix(v, "vp9"), strings.HasPrefix(v, "vp09"):
		return 1
	case strings.HasPrefix(v, "av01"), strings.HasPrefix(v, "av1"):
		return 2
	case v == "" && ext == "mp4":
		return 0
	default:
		return 3
	}
}

// isStream reports HLS/DASH-manifest formats. YouTube lists these next to the
// plain files, but they have no known size and advertise an inflated bitrate.
func isStream(f rawFormat) bool {
	return strings.HasPrefix(f.Protocol, "m3u8") || strings.Contains(f.Protocol, "dash")
}

func betterVideo(a, b rawFormat) bool {
	if sa, sb := isStream(a), isStream(b); sa != sb {
		return sb
	}
	if ra, rb := codecRank(a.Vcodec, a.Ext), codecRank(b.Vcodec, b.Ext); ra != rb {
		return ra < rb
	}
	return a.TBR > b.TBR
}

// isDRC reports YouTube's "dynamic range compression" tracks (IDs like
// "140-drc"): loudness-squashed variants, so prefer the original audio.
func isDRC(f rawFormat) bool { return strings.HasSuffix(f.FormatID, "-drc") }

// audioLangRank prefers the video's original audio track over AI-dubbed tracks
// on multi-language YouTube videos (where dubbed tracks have language_preference < 0
// or "dubbed" in format_note, while the original track has language_preference > 0).
func audioLangRank(f rawFormat, videoLang string) int {
	note := strings.ToLower(f.FormatNote)
	if f.LanguagePreference > 0 || strings.Contains(note, "original") || strings.Contains(note, "default") {
		return 0
	}
	if f.LanguagePreference < 0 || strings.Contains(note, "dubbed") {
		return 3
	}
	vLang := strings.ToLower(strings.TrimSpace(videoLang))
	fLang := strings.ToLower(strings.TrimSpace(f.Language))
	if vLang != "" && fLang != "" {
		vBase := strings.SplitN(vLang, "-", 2)[0]
		fBase := strings.SplitN(fLang, "-", 2)[0]
		if fLang == vLang || fBase == vBase {
			return 1
		}
		return 3
	}
	return 2
}

func betterAudio(a, b rawFormat, videoLang string) bool {
	if ra, rb := audioLangRank(a, videoLang), audioLangRank(b, videoLang); ra != rb {
		return ra < rb
	}
	if sa, sb := isStream(a), isStream(b); sa != sb {
		return sb
	}
	if da, db := isDRC(a), isDRC(b); da != db {
		return db
	}
	if a.ABR != b.ABR {
		return a.ABR > b.ABR
	}
	return a.TBR > b.TBR
}

const (
	subtitlePrefix     = "subs-"
	autoSubtitlePrefix = "subs-auto-"

	// AudioMP3Format and AudioM4AFormat are synthetic format ids, not yt-dlp
	// format ids. A job with one of these fetches the best audio stream and
	// converts it with ffmpeg, which gives phones a file they can play when
	// the site only streams Opus in WebM.
	AudioMP3Format = "audio-mp3"
	AudioM4AFormat = "audio-m4a"

	// YouTube exposes human captions in a handful of languages but automatic
	// ones in 150+. Listing every auto track would bury the real options, so
	// auto captions are only a fallback and only for common languages.
	maxHumanSubtitles = 12
	maxAutoSubtitles  = 5
)

// languages offered when a video has no human captions at all.
var autoSubtitleLangs = []string{"en", "es", "pt", "fr", "de", "hi", "ar", "ja", "ru", "id"}

// langPattern keeps language codes safe to hand to yt-dlp as --sub-langs values.
var langPattern = regexp.MustCompile(`^[A-Za-z][A-Za-z0-9_-]{0,31}$`)

// usableCaptionLang rejects non-caption "subtitle" tracks that yt-dlp lists
// alongside real ones, such as YouTube chat replay.
func usableCaptionLang(lang string) bool {
	if !langPattern.MatchString(lang) {
		return false
	}
	switch strings.ToLower(lang) {
	case "live_chat", "danmaku":
		return false
	}
	return true
}

// ParseSubtitleFormat splits a caption format ID into its language and whether
// it is auto-generated. Returns ok=false for any other format.
func ParseSubtitleFormat(formatID string) (lang string, auto bool, ok bool) {
	switch {
	case strings.HasPrefix(formatID, autoSubtitlePrefix):
		lang, auto = strings.TrimPrefix(formatID, autoSubtitlePrefix), true
	case strings.HasPrefix(formatID, subtitlePrefix):
		lang = strings.TrimPrefix(formatID, subtitlePrefix)
	default:
		return "", false, false
	}
	if !usableCaptionLang(lang) {
		return "", false, false
	}
	return lang, auto, true
}

// ParseAudioConvertFormat reports the yt-dlp --audio-format target ("mp3" or
// "m4a") for a converted audio format id. ok is false for every other format.
func ParseAudioConvertFormat(formatID string) (audioFormat string, ok bool) {
	switch formatID {
	case AudioMP3Format:
		return "mp3", true
	case AudioM4AFormat:
		return "m4a", true
	}
	return "", false
}

// captionLabel prefers the site's own track name ("English (US)") and falls
// back to the language code, which the UI localizes.
func captionLabel(lang string, entries []rawCaption) string {
	for _, e := range entries {
		if name := strings.TrimSpace(e.Name); name != "" {
			return name
		}
	}
	return lang
}

func captionRank(lang, original string) int {
	lang = strings.ToLower(lang)
	original = strings.ToLower(strings.TrimSpace(original))
	if original != "" && (lang == original || strings.HasPrefix(lang, original+"-")) {
		return 0
	}
	if lang == "en" || strings.HasPrefix(lang, "en-") {
		return 1
	}
	return 2
}

// parseSubtitles returns human caption tracks first, ordered original language,
// then English, then alphabetically. Auto captions are offered only when the
// video has no human ones, and only for a short list of common languages.
func parseSubtitles(raw rawInfo) []Subtitle {
	var human []Subtitle
	seen := make(map[string]bool, len(raw.Subtitles))
	for lang, entries := range raw.Subtitles {
		lang = strings.TrimSpace(lang)
		if !usableCaptionLang(lang) || seen[lang] {
			continue
		}
		seen[lang] = true
		human = append(human, Subtitle{
			Lang: lang, Label: captionLabel(lang, entries), FormatID: subtitlePrefix + lang,
		})
	}
	sort.SliceStable(human, func(i, j int) bool {
		ri, rj := captionRank(human[i].Lang, raw.Language), captionRank(human[j].Lang, raw.Language)
		if ri != rj {
			return ri < rj
		}
		return strings.ToLower(human[i].Lang) < strings.ToLower(human[j].Lang)
	})
	if len(human) > maxHumanSubtitles {
		human = human[:maxHumanSubtitles]
	}
	if len(human) > 0 {
		return human
	}

	candidates := append([]string{strings.TrimSpace(raw.Language)}, autoSubtitleLangs...)
	var auto []Subtitle
	seen = make(map[string]bool, maxAutoSubtitles)
	for _, lang := range candidates {
		if len(auto) >= maxAutoSubtitles {
			break
		}
		if !usableCaptionLang(lang) || seen[lang] {
			continue
		}
		entries, ok := raw.AutomaticCaptions[lang]
		if !ok {
			continue
		}
		seen[lang] = true
		auto = append(auto, Subtitle{
			Lang: lang, Label: captionLabel(lang, entries),
			FormatID: autoSubtitlePrefix + lang, Auto: true,
		})
	}
	return auto
}

func ParseInfo(data []byte) (*VideoInfo, error) {
	var raw rawInfo
	if err := json.Unmarshal(data, &raw); err != nil {
		return nil, err
	}
	if raw.IsLive || raw.LiveStatus == "is_live" {
		return nil, ErrLiveStream
	}

	var videoOnly, audioOnly, combined []rawFormat
	for _, f := range raw.Formats {
		hv, ha := hasVideo(f), hasAudio(f)
		if !hv && !ha {
			continue
		}
		switch {
		case hv && ha:
			combined = append(combined, f)
		case hv:
			videoOnly = append(videoOnly, f)
		case ha:
			audioOnly = append(audioOnly, f)
		}
	}

	bestAudio := map[string]rawFormat{}
	for _, a := range audioOnly {
		fam := extFamily(a.Ext)
		existing, ok := bestAudio[fam]
		if !ok || betterAudio(a, existing, raw.Language) {
			bestAudio[fam] = a
		}
	}

	// One option per resolution. YouTube offers most heights in several codecs
	// (H.264, VP9, AV1); listing them all just looks like duplicates to users.
	type candidate struct {
		f        rawFormat
		combined bool
	}
	best := map[int]candidate{}
	consider := func(f rawFormat, combined bool) {
		if f.Height <= 0 {
			return
		}
		if c, ok := best[f.Height]; ok {
			// Do not allow video-only to replace combined format if no audio stream exists
			if c.combined && !combined && len(bestAudio) == 0 {
				return
			}
			if !c.combined && combined {
				best[f.Height] = candidate{f, combined}
				return
			}
			if !betterVideo(f, c.f) {
				return
			}
		}
		best[f.Height] = candidate{f, combined}
	}
	for _, f := range combined {
		consider(f, true)
	}
	for _, f := range videoOnly {
		consider(f, false)
	}

	var formats []Format
	if len(best) == 0 {
		// Some extractors (e.g. LinkedIn) return progressive MP4s with null
		// dimensions and codecs. Pick the highest-bitrate progressive file.
		var fallback *rawFormat
		for i := range raw.Formats {
			f := raw.Formats[i]
			ext := strings.ToLower(f.Ext)
			if f.Vcodec == "none" || isStream(f) || (ext != "mp4" && ext != "webm" && ext != "mov") {
				continue
			}
			if fallback == nil || betterVideo(f, *fallback) {
				cp := f
				fallback = &cp
			}
		}
		if fallback != nil {
			sz, approx := effectiveSize(fallback.Filesize, fallback.FilesizeApprox)
			label := strings.ToUpper(fallback.Ext)
			if sz > 0 {
				label += " " + fmtSize(sz, approx)
			}
			formats = append(formats, Format{
				FormatID: fallback.FormatID, Label: label, Ext: fallback.Ext,
				Filesize: sz, FilesizeApprox: approx,
				HasVideo: true, HasAudio: true,
			})
		}
	}
	for _, c := range best {
		f := c.f
		if c.combined {
			sz, approx := effectiveSize(f.Filesize, f.FilesizeApprox)
			label := fmt.Sprintf("%dp %s", resHeight(f.Width, f.Height), strings.ToUpper(f.Ext))
			if sz > 0 {
				label += " " + fmtSize(sz, approx)
			}
			formats = append(formats, Format{
				FormatID: f.FormatID, Label: label, Ext: f.Ext,
				Width: f.Width, Height: f.Height, Filesize: sz, FilesizeApprox: approx,
				HasVideo: true, HasAudio: true,
			})
			continue
		}

		mergedID := f.FormatID
		outExt := f.Ext
		var sz int64
		approx := true

		for _, pref := range []string{"mp4", "webm"} {
			if a, ok := bestAudio[pref]; ok {
				mergedID = f.FormatID + "+" + a.FormatID
				vsz, _ := effectiveSize(f.Filesize, f.FilesizeApprox)
				asz, _ := effectiveSize(a.Filesize, a.FilesizeApprox)
				if vsz > 0 && asz > 0 {
					sz = vsz + asz // unknown video size: show nothing rather than just the audio size
				}
				approx = f.FilesizeApprox > 0 || a.FilesizeApprox > 0
				outExt = "mp4"
				break
			}
		}

		label := fmt.Sprintf("%dp %s", resHeight(f.Width, f.Height), strings.ToUpper(outExt))
		if sz > 0 {
			label += " " + fmtSize(sz, approx)
		}
		formats = append(formats, Format{
			FormatID: mergedID, Label: label, Ext: outExt,
			Width: f.Width, Height: f.Height, Filesize: sz, FilesizeApprox: approx,
			HasVideo: true, HasAudio: len(bestAudio) > 0,
		})
	}

	// Conversions come first so the Audio tab opens on a format every phone
	// can play. A target the site already streams natively is skipped, so an
	// AAC source does not also show a converted M4A row next to the original.
	if len(bestAudio) > 0 {
		if _, native := bestAudio["mp3"]; !native {
			formats = append(formats, Format{
				FormatID: AudioMP3Format, Label: "MP3 (converted)", Ext: "mp3", HasAudio: true,
			})
		}
		if _, native := bestAudio["mp4"]; !native {
			formats = append(formats, Format{
				FormatID: AudioM4AFormat, Label: "M4A (converted)", Ext: "m4a", HasAudio: true,
			})
		}
	}

	added := 0
	for _, pref := range []string{"mp4", "webm", "mp3"} {
		if added >= 2 {
			break
		}
		a, ok := bestAudio[pref]
		if !ok {
			continue
		}
		sz, approxSz := effectiveSize(a.Filesize, a.FilesizeApprox)
		abrStr := ""
		if a.ABR > 0 {
			abrStr = fmt.Sprintf(" %.0fk", a.ABR)
		}
		label := fmt.Sprintf("Audio only (%s%s)", strings.ToUpper(a.Ext), abrStr)
		if sz > 0 {
			label += " " + fmtSize(sz, approxSz)
		}
		formats = append(formats, Format{
			FormatID: a.FormatID, Label: label, Ext: a.Ext,
			Filesize: sz, FilesizeApprox: approxSz, HasAudio: true,
		})
		added++
	}

	sort.SliceStable(formats, func(i, j int) bool {
		return formats[i].Height > formats[j].Height
	})

	return &VideoInfo{
		ID:        raw.ID,
		Title:     cleanTitle(raw.Title, raw.Uploader),
		Author:    raw.Uploader,
		Thumbnail: raw.Thumbnail,
		URL:       raw.WebpageURL,
		Duration:  int(math.Round(raw.Duration)),
		Formats:   formats,
		Subtitles: parseSubtitles(raw),
	}, nil
}

var statsRegex = regexp.MustCompile(`(?i)^\s*[\d.,]+[kmb]?\s*(views?|reactions?|likes?|plays?|reposts?)\b`)

func cleanTitle(title, author string) string {
	title = strings.TrimSpace(title)
	if title == "" {
		return "video"
	}

	// Remove pipes like "stats | title | author"
	if strings.Contains(title, " | ") {
		parts := strings.Split(title, " | ")
		// Drop leading stats part (e.g. "288K views · 19K reactions")
		if len(parts) > 1 && statsRegex.MatchString(parts[0]) {
			parts = parts[1:]
		}
		// Drop trailing author part if it matches the author/uploader
		if len(parts) > 1 && author != "" && strings.EqualFold(strings.TrimSpace(parts[len(parts)-1]), strings.TrimSpace(author)) {
			parts = parts[:len(parts)-1]
		}
		title = strings.TrimSpace(strings.Join(parts, " - "))
	}

	// Drop newline clutter: keep the first substantive line
	if idx := strings.IndexAny(title, "\r\n"); idx >= 0 {
		title = strings.TrimSpace(title[:idx])
	}

	// If post contains an intro arrow marker like " ↓" or " ⬇", take the headline before it
	for _, marker := range []string{" ↓", " ⬇", " :", " - "} {
		if idx := strings.Index(title, marker); idx >= 15 && idx <= 100 {
			title = strings.TrimSpace(title[:idx])
			break
		}
	}

	// If title is a massive paragraph, truncate cleanly at word boundary
	runes := []rune(title)
	if len(runes) > 100 {
		cutoff := 95
		for i := cutoff; i > 40; i-- {
			if runes[i] == ' ' || runes[i] == '.' || runes[i] == ',' {
				cutoff = i
				break
			}
		}
		title = strings.TrimSpace(string(runes[:cutoff])) + "…"
	}

	if title == "" {
		return "video"
	}
	return title
}

// ParseGallery transforms gallerydl metadata into VideoInfo format options.
func ParseGallery(g *gallerydl.GalleryInfo) *VideoInfo {
	if g == nil || len(g.Photos) == 0 {
		return nil
	}
	var formats []Format

	// If there are multiple photos, offer All Photos (ZIP) as the first option
	if len(g.Photos) > 1 {
		formats = append(formats, Format{
			FormatID: "photo-all-zip",
			Label:    fmt.Sprintf("All Photos (ZIP · %d images)", len(g.Photos)),
			Ext:      "zip",
			HasPhoto: true,
		})
	}

	for _, p := range g.Photos {
		label := fmt.Sprintf("Photo %d", p.Index)
		if p.Width > 0 && p.Height > 0 {
			label += fmt.Sprintf(" (%dx%d)", p.Width, p.Height)
		}
		if p.Filesize > 0 {
			label += " " + fmtSize(p.Filesize, false)
		} else if p.Ext != "" {
			label += " " + strings.ToUpper(p.Ext)
		}

		formats = append(formats, Format{
			FormatID: fmt.Sprintf("photo-%d", p.Index),
			Label:    label,
			Ext:      p.Ext,
			Height:   p.Height,
			Filesize: p.Filesize,
			HasPhoto: true,
			PhotoURL: p.URL,
		})
	}

	return &VideoInfo{
		ID:         "gallery",
		Title:      cleanTitle(g.Title, g.Author),
		Author:     g.Author,
		Thumbnail:  g.Thumbnail,
		URL:        g.URL,
		Formats:    formats,
		IsGallery:  true,
		PhotoCount: len(g.Photos),
	}
}
