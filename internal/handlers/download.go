package handlers

import (
	"encoding/json"
	"fmt"
	"log"
	"mime"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"regexp"
	"strings"

	"Saveit/internal/formats"
	"Saveit/internal/jobs"
	"Saveit/utils"
)

var (
	formatIDRegex = regexp.MustCompile(`^[a-zA-Z0-9+_-]{1,64}$`)
	jobIDRegex    = regexp.MustCompile(`^[a-f0-9]{24}$`)
)

// StartDownload: POST /api/download {url, format, title, start?, end?, gif?} -> job snapshot.
// start and end are optional seconds that clip the download to a time range;
// gif encodes a short video clip (at most 15s) into a looped GIF.
func (h *Handler) StartDownload(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodPost {
		writeError(w, http.StatusMethodNotAllowed, "method not allowed")
		return
	}
	var req struct {
		URL    string `json:"url"`
		Format string `json:"format"`
		Title  string `json:"title"`
		Start  int    `json:"start"`
		End    int    `json:"end"`
		GIF    bool   `json:"gif"`
	}
	if err := json.NewDecoder(http.MaxBytesReader(w, r.Body, 8<<10)).Decode(&req); err != nil {
		writeError(w, http.StatusBadRequest, "invalid request body")
		return
	}
	clientIP := utils.ClientIP(r)
	if req.URL == "" || !utils.ValidateURL(req.URL) {
		log.Printf("[download] invalid or unsupported url=%s ip=%s", req.URL, clientIP)
		writeError(w, http.StatusBadRequest, utils.UnsupportedMessage(req.URL))
		return
	}
	if !formatIDRegex.MatchString(req.Format) {
		log.Printf("[download] invalid format=%s url=%s ip=%s", req.Format, req.URL, clientIP)
		writeError(w, http.StatusBadRequest, "invalid format")
		return
	}
	clip := jobs.Clip{Start: req.Start, End: req.End, GIF: req.GIF}
	if err := clip.Validate(); err != nil {
		log.Printf("[download] invalid clip start=%d end=%d gif=%v url=%s ip=%s", req.Start, req.End, req.GIF, req.URL, clientIP)
		writeError(w, http.StatusBadRequest, err.Error())
		return
	}
	if clip.Enabled() {
		_, _, isSubtitle := formats.ParseSubtitleFormat(req.Format)
		if isSubtitle || strings.HasPrefix(req.Format, "photo-") {
			writeError(w, http.StatusBadRequest, "Clips are only available for video and audio.")
			return
		}
		if clip.GIF && isAudioOnlyFormat(req.Format) {
			writeError(w, http.StatusBadRequest, "GIF export is only available for video formats.")
			return
		}
	}
	job := h.Jobs.StartClip(req.URL, req.Format, utils.SanitizeTitle(req.Title), clip)
	log.Printf("[download] start job=%s url=%s format=%s clip=%d-%d gif=%v title=%q ip=%s",
		job.ID, req.URL, req.Format, clip.Start, clip.End, clip.GIF, req.Title, clientIP)
	writeJSON(w, http.StatusAccepted, job.Snapshot())
}

func isAudioOnlyFormat(format string) bool {
	f := strings.ToLower(format)
	return !strings.Contains(f, "+") && (strings.Contains(f, "audio") ||
		f == "139" || f == "140" || f == "141" || f == "249" || f == "250" || f == "251")
}

// CancelDownload: POST /api/download/cancel?id=... (also accepts sendBeacon).
func (h *Handler) CancelDownload(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodPost {
		writeError(w, http.StatusMethodNotAllowed, "method not allowed")
		return
	}
	id := r.URL.Query().Get("id")
	if !jobIDRegex.MatchString(id) {
		writeError(w, http.StatusBadRequest, "invalid id")
		return
	}
	stopped := h.Jobs.Cancel(id)
	writeJSON(w, http.StatusOK, map[string]bool{"stopped": stopped})
}

// DownloadStatus: GET /api/download/status?id=...
func (h *Handler) DownloadStatus(w http.ResponseWriter, r *http.Request) {
	id := r.URL.Query().Get("id")
	if !jobIDRegex.MatchString(id) {
		writeError(w, http.StatusBadRequest, "invalid id")
		return
	}
	job, ok := h.Jobs.Get(id)
	if !ok {
		writeError(w, http.StatusNotFound, "This download has expired. Please start it again.")
		return
	}
	writeJSON(w, http.StatusOK, job.Snapshot())
}

// DownloadFile: GET /download/file?id=... serves the finished file with
// Content-Length and Range support, so browsers show real progress and can resume.
func (h *Handler) DownloadFile(w http.ResponseWriter, r *http.Request) {
	id := r.URL.Query().Get("id")
	if !jobIDRegex.MatchString(id) {
		http.Error(w, "invalid id", http.StatusBadRequest)
		return
	}
	job, ok := h.Jobs.Get(id)
	if !ok {
		http.Error(w, "This download has expired. Go back and start it again.", http.StatusNotFound)
		return
	}
	path, name, ok := job.File()
	if !ok {
		http.Error(w, "This download isn't ready yet.", http.StatusConflict)
		return
	}
	f, err := os.Open(path)
	if err != nil {
		http.Error(w, "This download has expired. Go back and start it again.", http.StatusGone)
		return
	}
	defer f.Close()
	st, err := f.Stat()
	if err != nil {
		http.Error(w, "file error", http.StatusInternalServerError)
		return
	}

	ctype := mediaTypes[strings.ToLower(filepath.Ext(path))]
	if ctype == "" {
		ctype = mime.TypeByExtension(filepath.Ext(path))
	}
	if ctype == "" {
		ctype = "application/octet-stream"
	}
	w.Header().Set("Content-Type", ctype)
	w.Header().Set("Content-Disposition", contentDisposition(name))
	w.Header().Set("X-Content-Type-Options", "nosniff")
	w.Header().Set("Cache-Control", "private, no-store")
	log.Printf("[download] serving file job=%s name=%q size=%d ip=%s", id, name, st.Size(), utils.ClientIP(r))
	http.ServeContent(w, r, "", st.ModTime(), f)
}

// Slim container images often lack /etc/mime.types, so map the usual outputs.
var mediaTypes = map[string]string{
	".mp4":  "video/mp4",
	".m4a":  "audio/mp4",
	".webm": "video/webm",
	".mkv":  "video/x-matroska",
	".mp3":  "audio/mpeg",
	".opus": "audio/ogg",
	".jpg":  "image/jpeg",
	".jpeg": "image/jpeg",
	".png":  "image/png",
	".webp": "image/webp",
	".gif":  "image/gif",
	".zip":  "application/zip",
	".srt":  "application/x-subrip",
	".vtt":  "text/vtt",
}

// contentDisposition sets an ASCII fallback plus an RFC 5987 UTF-8 filename.
func contentDisposition(name string) string {
	ascii := strings.Map(func(r rune) rune {
		if r < 0x20 || r > 0x7e || r == '"' || r == '\\' {
			return '_'
		}
		return r
	}, name)
	return fmt.Sprintf(`attachment; filename="%s"; filename*=UTF-8''%s`, ascii, url.PathEscape(name))
}
