// Package jobs runs yt-dlp downloads in the background, independent of any
// single HTTP request. Clients start a job, poll its progress, then fetch the
// finished file with a normal (resumable, Content-Length aware) GET.
//
// This replaces the old "hold the request open while yt-dlp downloads and
// merges the whole file" approach, which tripped proxy timeouts (Cloudflare
// drops requests that send no bytes for ~100s) and let unbounded parallel
// downloads get the container OOM-killed.
package jobs

import (
	"bufio"
	"context"
	"crypto/rand"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"log"
	"os"
	"os/exec"
	"path/filepath"
	"sort"
	"strconv"
	"strings"
	"sync"
	"time"

	"Saveit/internal/formats"
	"Saveit/internal/gallerydl"
	"Saveit/internal/ytdlp"
)

type Status string

const (
	StatusQueued  Status = "queued"
	StatusRunning Status = "running"
	StatusDone    Status = "done"
	StatusFailed  Status = "failed"
)

// MaxGIFSeconds caps GIF clip length so ffmpeg palette encoding stays fast
// and within the container's memory and disk budgets.
const MaxGIFSeconds = 15

// Clip is a time range in seconds from the start of the media. Zero values
// mean no clip, so the whole file is downloaded.
type Clip struct {
	Start int  `json:"start,omitempty"`
	End   int  `json:"end,omitempty"`
	GIF   bool `json:"gif,omitempty"`
}

// Enabled reports whether the clip selects a range.
func (c Clip) Enabled() bool { return c.Start > 0 || c.End > 0 }

// Validate rejects ranges yt-dlp cannot cut. Messages are shown to users.
func (c Clip) Validate() error {
	switch {
	case c.Start < 0 || c.End < 0:
		return errors.New("Clip times must be positive.")
	case !c.Enabled():
		if c.GIF {
			return errors.New("GIF export requires a clip time range.")
		}
		return nil
	case c.End <= c.Start:
		return errors.New("Clip end must be after the start.")
	case c.End > 24*60*60:
		return errors.New("Clips can be at most 24 hours long.")
	case c.GIF && c.End-c.Start > MaxGIFSeconds:
		return fmt.Errorf("GIF clips can be at most %d seconds long.", MaxGIFSeconds)
	}
	return nil
}

// Section is the yt-dlp --download-sections value, or "" when no clip is set.
func (c Clip) Section() string {
	if !c.Enabled() {
		return ""
	}
	return fmt.Sprintf("*%d-%d", c.Start, c.End)
}

// clipLabel names a clip in a filename: 30s, 1m30s, 1h02m05s.
func clipLabel(sec int) string {
	h, m, s := sec/3600, (sec%3600)/60, sec%60
	switch {
	case h > 0:
		return fmt.Sprintf("%dh%02dm%02ds", h, m, s)
	case m > 0:
		return fmt.Sprintf("%dm%02ds", m, s)
	default:
		return fmt.Sprintf("%ds", s)
	}
}

type Config struct {
	Dir           string        // where finished files live
	MaxConcurrent int           // simultaneous yt-dlp processes
	JobTimeout    time.Duration // hard cap for a single download
	TTL           time.Duration // how long finished files are kept for re-download
	AbandonAfter  time.Duration // cancel unfinished jobs nobody is polling
	MaxDiskBytes  int64         // soft cap on total finished files kept on disk (0 = unlimited)
	OnComplete    func(mediaURL, format string, size int64)
}

type Job struct {
	ID       string
	key      string
	url      string
	format   string
	title    string
	clip     Clip
	cancel   context.CancelFunc
	mu       sync.RWMutex
	status   Status
	phase    string
	part     int
	dl       int64
	total    int64
	speed    float64
	eta      int64
	path     string
	size     int64
	errMsg   string
	finished time.Time
	seen     time.Time
	users    int // clients waiting on this job; it is only cancelled when this hits 0
}

// Snapshot is the JSON shape returned to the client.
type Snapshot struct {
	ID       string  `json:"id"`
	Status   Status  `json:"status"`
	Phase    string  `json:"phase,omitempty"`
	Part     int     `json:"part,omitempty"`
	Progress float64 `json:"progress"`
	Done     int64   `json:"downloaded_bytes"`
	Total    int64   `json:"total_bytes"`
	Speed    float64 `json:"speed"`
	ETA      int64   `json:"eta"`
	Size     int64   `json:"size,omitempty"`
	Error    string  `json:"error,omitempty"`
}

func (j *Job) Snapshot() Snapshot {
	j.mu.RLock()
	defer j.mu.RUnlock()
	s := Snapshot{
		ID: j.ID, Status: j.status, Phase: j.phase, Part: j.part,
		Done: j.dl, Total: j.total, Speed: j.speed, ETA: j.eta,
		Size: j.size, Error: j.errMsg,
	}
	switch {
	case j.status == StatusDone:
		s.Progress = 100
	case j.total > 0:
		s.Progress = float64(j.dl) * 100 / float64(j.total)
		if s.Progress > 100 {
			s.Progress = 100
		}
	}
	return s
}

// File returns the finished file path and the download filename to offer.
func (j *Job) File() (path, filename string, ok bool) {
	j.mu.Lock()
	defer j.mu.Unlock()
	if j.status != StatusDone {
		return "", "", false
	}
	j.seen = time.Now()
	name := j.title + filepath.Ext(j.path)
	if lang, _, isSubtitle := formats.ParseSubtitleFormat(j.format); isSubtitle {
		name = j.title + "." + lang + filepath.Ext(j.path)
	} else if j.clip.Enabled() {
		name = fmt.Sprintf("%s (clip %s-%s)%s", j.title,
			clipLabel(j.clip.Start), clipLabel(j.clip.End), filepath.Ext(j.path))
	}
	return j.path, name, true
}

func (j *Job) touch() {
	j.mu.Lock()
	j.seen = time.Now()
	j.mu.Unlock()
}

type Manager struct {
	cfg  Config
	sem  chan struct{}
	mu   sync.Mutex
	byID map[string]*Job
	byK  map[string]*Job
}

func NewManager(cfg Config) (*Manager, error) {
	if cfg.MaxConcurrent < 1 {
		cfg.MaxConcurrent = 1
	}
	// Start from a clean slate: anything left over is from a previous process.
	_ = os.RemoveAll(cfg.Dir)
	if err := os.MkdirAll(cfg.Dir, 0o755); err != nil {
		return nil, err
	}
	m := &Manager{
		cfg:  cfg,
		sem:  make(chan struct{}, cfg.MaxConcurrent),
		byID: map[string]*Job{},
		byK:  map[string]*Job{},
	}
	go m.janitor()
	return m, nil
}

// Start returns an existing job for the same url+format (so repeat clicks and
// repeat visitors reuse an in-progress or finished download) or starts a new one.
func (m *Manager) Start(videoURL, format, title string) *Job {
	return m.StartClip(videoURL, format, title, Clip{})
}

// StartClip is Start with an optional time range. The job key includes the
// clip, so one user's 30 second cut is never served to another.
func (m *Manager) StartClip(videoURL, format, title string, clip Clip) *Job {
	key := jobKey(videoURL, format, clip)

	m.mu.Lock()
	defer m.mu.Unlock()
	if j, ok := m.byK[key]; ok {
		j.mu.Lock()
		reusable := j.status != StatusFailed
		if reusable {
			j.seen = time.Now()
			j.title = title
			j.users++
		}
		j.mu.Unlock()
		if reusable {
			return j
		}
	}

	ctx, cancel := context.WithTimeout(context.Background(), m.cfg.JobTimeout)
	j := &Job{
		ID: newID(), key: key, url: videoURL, format: format, title: title, clip: clip,
		cancel: cancel, status: StatusQueued, seen: time.Now(), users: 1,
	}
	m.byID[j.ID] = j
	m.byK[key] = j
	go m.run(ctx, j)
	return j
}

// jobKey is the dedupe key. A full download keeps the original url+format
// hash; a clipped job hashes the range too so it gets its own job.
func jobKey(videoURL, format string, clip Clip) string {
	raw := videoURL + "\x00" + format
	if clip.Enabled() {
		raw += fmt.Sprintf("\x00%d-%d", clip.Start, clip.End)
	}
	if clip.GIF {
		raw += "\x00gif"
	}
	sum := sha256.Sum256([]byte(raw))
	return hex.EncodeToString(sum[:])
}

func (m *Manager) Get(id string) (*Job, bool) {
	m.mu.Lock()
	j, ok := m.byID[id]
	m.mu.Unlock()
	if ok {
		j.touch()
	}
	return j, ok
}

// Cancel withdraws one client's interest. The download only stops when no one
// else is waiting on the same job (same url+format shared between users).
func (m *Manager) Cancel(id string) bool {
	m.mu.Lock()
	j, ok := m.byID[id]
	m.mu.Unlock()
	if !ok {
		return false
	}
	j.mu.Lock()
	defer j.mu.Unlock()
	if j.status != StatusQueued && j.status != StatusRunning {
		return false
	}
	j.users--
	if j.users <= 0 {
		j.cancel()
		return true
	}
	return false
}

func (m *Manager) run(ctx context.Context, j *Job) {
	defer j.cancel()

	select {
	case m.sem <- struct{}{}:
		defer func() { <-m.sem }()
	case <-ctx.Done():
		if ctx.Err() == context.Canceled {
			m.fail(j, errors.New("download was cancelled"))
		} else {
			m.fail(j, errors.New("timed out waiting for a free download slot"))
		}
		return
	}

	j.mu.Lock()
	j.status = StatusRunning
	j.phase = "downloading"
	j.mu.Unlock()
	log.Printf("[jobs] %s starting download url=%s format=%s", j.ID, j.url, j.format)

	prefix := filepath.Join(m.cfg.Dir, j.ID)
	path, err := m.download(ctx, j, prefix)
	if err != nil {
		cleanup(prefix)
		m.fail(j, err)
		return
	}
	st, err := os.Stat(path)
	if err != nil {
		cleanup(prefix)
		m.fail(j, err)
		return
	}

	log.Printf("[jobs] %s finished download url=%s size=%d", j.ID, j.url, st.Size())

	j.mu.Lock()
	j.status = StatusDone
	j.phase = ""
	j.path = path
	j.size = st.Size()
	j.finished = time.Now()
	j.seen = j.finished
	j.mu.Unlock()

	if m.cfg.OnComplete != nil {
		m.cfg.OnComplete(j.url, j.format, st.Size())
	}

	m.evictIfOverLimit(j.ID)
}

func (m *Manager) download(ctx context.Context, j *Job, prefix string) (string, error) {
	if strings.HasPrefix(j.format, "photo-") {
		return m.downloadPhoto(ctx, j, prefix)
	}
	if lang, auto, ok := formats.ParseSubtitleFormat(j.format); ok {
		return m.downloadSubtitle(ctx, j, prefix, lang, auto)
	}

	proxyEnabled := ytdlp.ProxyDownloadsEnabled()
	var path string
	var err error
	if proxyEnabled && ytdlp.IsYouTubeURL(j.url) {
		const maxAttempts = 5
		for attempt := 1; attempt <= maxAttempts; attempt++ {
			proxyURL := ytdlp.DownloadProxyURL()
			if attempt > 1 {
				if fb := ytdlp.FallbackProxyURL(); fb != "" {
					proxyURL = fb
				}
				log.Printf("[jobs] %s youtube proxy attempt %d/%d (prev error: %v)", j.ID, attempt, maxAttempts, err)
				resetAttempt(j, prefix)
			}
			path, err = m.runYTDLP(ctx, j, prefix, proxyURL)
			if err == nil || ctx.Err() != nil || ytdlp.IsTerminalErr(err) {
				break
			}
		}
	} else {
		path, err = m.runYTDLP(ctx, j, prefix, "")
		if err != nil && proxyEnabled && ctx.Err() == nil && !ytdlp.IsTerminalErr(err) {
			const maxAttempts = 3
			for attempt := 1; attempt <= maxAttempts; attempt++ {
				proxyURL := ytdlp.DownloadProxyURL()
				if attempt > 1 {
					if fb := ytdlp.FallbackProxyURL(); fb != "" {
						proxyURL = fb
					}
				}
				log.Printf("[jobs] %s download proxy attempt %d/%d (prev error: %v)", j.ID, attempt, maxAttempts, err)
				resetAttempt(j, prefix)
				path, err = m.runYTDLP(ctx, j, prefix, proxyURL)
				if err == nil || ctx.Err() != nil || ytdlp.IsTerminalErr(err) {
					break
				}
			}
		}
	}
	if err != nil {
		return "", err
	}
	if j.clip.GIF {
		return m.convertToGIF(ctx, j, prefix, path)
	}
	return path, nil
}

func resetAttempt(j *Job, prefix string) {
	cleanup(prefix)
	j.mu.Lock()
	j.phase = "downloading"
	j.part = 0
	j.dl = 0
	j.total = 0
	j.speed = 0
	j.eta = 0
	j.mu.Unlock()
}

// convertToGIF encodes a clipped video into a looped GIF with a two-pass
// palette in a single filter graph, capped at 480px wide and 12 fps so
// conversion stays fast and within container memory limits.
func (m *Manager) convertToGIF(ctx context.Context, j *Job, prefix, srcPath string) (string, error) {
	j.mu.Lock()
	j.phase = "converting"
	j.speed = 0
	j.eta = 0
	j.mu.Unlock()

	gifPath := prefix + ".gif"
	const filter = "fps=12,scale=480:-1:flags=lanczos,split[s0][s1];[s0]palettegen=stats_mode=diff[p];[s1][p]paletteuse=dither=bayer:bayer_scale=3"
	cmd := exec.CommandContext(ctx, "ffmpeg",
		"-y", "-v", "error",
		"-i", srcPath,
		"-vf", filter,
		"-loop", "0",
		gifPath,
	)
	killGroup(cmd)
	cmd.WaitDelay = 5 * time.Second

	out, err := cmd.CombinedOutput()
	if err != nil {
		_ = os.Remove(gifPath)
		if ctx.Err() == context.Canceled {
			return "", errors.New("download was cancelled")
		}
		if ctx.Err() == context.DeadlineExceeded {
			return "", errors.New("download timed out")
		}
		msg := strings.ToLower(string(out))
		if strings.Contains(msg, "does not contain any stream") || strings.Contains(msg, "matches no streams") {
			return "", errors.New("GIF export is only available for video formats.")
		}
		log.Printf("[jobs] %s ffmpeg gif conversion failed: %v (%s)", j.ID, err, strings.TrimSpace(string(out)))
		return "", errors.New("Could not convert this clip to a GIF. Try a different video quality.")
	}
	_ = os.Remove(srcPath)
	return gifPath, nil
}

func (m *Manager) runYTDLP(ctx context.Context, j *Job, prefix, proxyURL string) (string, error) {
	localProxy := ""
	if proxyURL != "" {
		var closeBridge func()
		localProxy, closeBridge = ytdlp.StartProxyBridge(proxyURL)
		defer closeBridge()
	}

	formatID := j.format
	if j.clip.GIF {
		// GIFs have no audio, so skip the separate audio stream and merge step.
		formatID, _, _ = strings.Cut(formatID, "+")
	}
	opts := ytdlp.DownloadOpts{
		URL:         j.url,
		FormatID:    formatID,
		OutTemplate: prefix + ".%(ext)s",
		Section:     j.clip.Section(),
		ProxyURL:    localProxy,
	}
	// Converted audio formats carry no yt-dlp stream id: fetch the best audio
	// stream and let ffmpeg produce the mp3 or m4a file.
	if audioFormat, ok := formats.ParseAudioConvertFormat(j.format); ok {
		opts.AudioFormat = audioFormat
	}
	args := ytdlp.DownloadArgs(opts)
	return m.runProcess(ctx, j, args, func() (string, error) { return findOutput(prefix) })
}

// downloadSubtitle fetches one caption track. Captions are tiny, but YouTube
// still gates them with the same bot checks as metadata, so YouTube skips the
// direct attempt and other sites retry through the proxy on failure.
func (m *Manager) downloadSubtitle(ctx context.Context, j *Job, prefix, lang string, auto bool) (string, error) {
	j.mu.Lock()
	j.phase = "downloading"
	j.mu.Unlock()

	find := func() (string, error) { return findSubtitle(prefix, lang) }
	runSub := func(proxyURL string) (string, error) {
		base := ytdlp.SubtitleArgs(j.url, lang, auto, prefix+".%(ext)s", false)
		if proxyURL != "" {
			localProxy, closeBridge := ytdlp.StartProxyBridge(proxyURL)
			defer closeBridge()
			// Insert --proxy right before the trailing "-- <url>" arguments.
			n := len(base)
			withProxy := append([]string{}, base[:n-2]...)
			withProxy = append(withProxy, "--proxy", localProxy)
			withProxy = append(withProxy, base[n-2:]...)
			base = withProxy
		}
		return m.runProcess(ctx, j, base, find)
	}

	if !ytdlp.ProxyDownloadsEnabled() {
		return runSub("")
	}
	if !ytdlp.IsYouTubeURL(j.url) {
		path, err := runSub("")
		if err == nil || ctx.Err() != nil || ytdlp.IsTerminalErr(err) {
			return path, err
		}
		log.Printf("[jobs] %s captions failed (%v), retrying via proxy", j.ID, err)
		cleanup(prefix)
	}

	path, err := runSub(ytdlp.DownloadProxyURL())
	if err != nil && ctx.Err() == nil && !ytdlp.IsTerminalErr(err) {
		if fb := ytdlp.FallbackProxyURL(); fb != "" {
			log.Printf("[jobs] %s captions static proxy failed (%v), retrying via rotating proxy", j.ID, err)
			cleanup(prefix)
			path, err = runSub(fb)
		}
	}
	return path, err
}

// runProcess runs one yt-dlp command, feeds its progress lines into the job
// snapshot, and turns the last ERROR line into a user-facing message.
func (m *Manager) runProcess(ctx context.Context, j *Job, args []string, find func() (string, error)) (string, error) {
	cmd := exec.CommandContext(ctx, "yt-dlp", args...)
	killGroup(cmd)
	cmd.WaitDelay = 5 * time.Second

	pr, pw := io.Pipe()
	cmd.Stdout = pw
	cmd.Stderr = pw

	if err := cmd.Start(); err != nil {
		return "", fmt.Errorf("start yt-dlp: %w", err)
	}

	var lastErr string
	scanDone := make(chan struct{})
	go func() {
		defer close(scanDone)
		sc := bufio.NewScanner(pr)
		sc.Buffer(make([]byte, 64*1024), 1024*1024)
		for sc.Scan() {
			line := sc.Text()
			if m.handleLine(j, line) {
				continue
			}
			if strings.HasPrefix(line, "ERROR:") {
				lastErr = line
			}
		}
		_, _ = io.Copy(io.Discard, pr)
	}()

	waitErr := cmd.Wait()
	pw.Close()
	<-scanDone

	if waitErr != nil {
		if ctx.Err() == context.DeadlineExceeded {
			return "", errors.New("download took too long and was stopped")
		}
		if ctx.Err() == context.Canceled {
			return "", errors.New("download was cancelled")
		}
		if lastErr != "" {
			return "", errors.New(ytdlp.CleanError(lastErr))
		}
		return "", fmt.Errorf("yt-dlp: %w", waitErr)
	}

	return find()
}

func (m *Manager) downloadPhoto(ctx context.Context, j *Job, prefix string) (string, error) {
	j.mu.Lock()
	j.phase = "downloading"
	j.dl = 1
	j.total = 100
	j.mu.Unlock()

	if j.format == "photo-all-zip" {
		photosDir := prefix + "_gallery"
		files, err := gallerydl.DownloadAll(ctx, j.url, photosDir)
		if err != nil {
			_ = os.RemoveAll(photosDir)
			return "", err
		}
		j.mu.Lock()
		j.phase = "merging"
		j.dl = 85
		j.mu.Unlock()

		zipPath := prefix + ".zip"
		if err := gallerydl.CreateZip(zipPath, files); err != nil {
			_ = os.RemoveAll(photosDir)
			return "", fmt.Errorf("failed to package zip: %w", err)
		}
		_ = os.RemoveAll(photosDir)
		return zipPath, nil
	}

	idxStr := strings.TrimPrefix(j.format, "photo-")
	idx, err := strconv.Atoi(idxStr)
	if err != nil || idx < 1 {
		idx = 1
	}

	photoDir := prefix + "_single"
	filePath, err := gallerydl.DownloadSingle(ctx, j.url, idx, photoDir)
	if err != nil {
		_ = os.RemoveAll(photoDir)
		return "", err
	}

	ext := filepath.Ext(filePath)
	finalPath := prefix + ext
	if err := os.Rename(filePath, finalPath); err != nil {
		_ = os.RemoveAll(photoDir)
		return "", err
	}
	_ = os.RemoveAll(photoDir)
	return finalPath, nil
}

// handleLine parses our custom progress template; returns true if consumed.
func (m *Manager) handleLine(j *Job, line string) bool {
	switch {
	case strings.HasPrefix(line, ytdlp.ProgressPrefix):
		f := strings.Fields(strings.TrimPrefix(line, ytdlp.ProgressPrefix))
		if len(f) < 5 {
			return true
		}
		dl := parseInt(f[0])
		total := parseInt(f[1])
		if total <= 0 {
			total = parseInt(f[2])
		}
		j.mu.Lock()
		if dl < j.dl/2 && j.dl > 0 {
			j.part++ // second stream (audio) of a merged download started
		}
		if j.part == 0 {
			j.part = 1
		}
		j.dl, j.total = dl, total
		j.speed, _ = strconv.ParseFloat(f[3], 64)
		j.eta = parseInt(f[4])
		j.phase = "downloading"
		j.mu.Unlock()
		return true
	case strings.HasPrefix(line, "[Merger]"), strings.HasPrefix(line, "[VideoRemuxer]"),
		strings.HasPrefix(line, "[FixupM3u8]"), strings.HasPrefix(line, "[FixupM4a]"):
		j.mu.Lock()
		j.phase = "merging"
		j.mu.Unlock()
		return true
	case strings.HasPrefix(line, "[ExtractAudio]"):
		j.mu.Lock()
		j.phase = "converting"
		j.mu.Unlock()
		return true
	}
	return false
}

func (m *Manager) fail(j *Job, err error) {
	log.Printf("[jobs] %s failed: %v", j.ID, err)
	j.mu.Lock()
	j.status = StatusFailed
	j.phase = ""
	j.errMsg = err.Error()
	j.finished = time.Now()
	j.mu.Unlock()
}

func (m *Manager) janitor() {
	t := time.NewTicker(30 * time.Second)
	defer t.Stop()
	for range t.C {
		now := time.Now()
		m.mu.Lock()
		for id, j := range m.byID {
			j.mu.RLock()
			status, seen, finished, path := j.status, j.seen, j.finished, j.path
			j.mu.RUnlock()

			switch status {
			case StatusQueued, StatusRunning:
				if now.Sub(seen) > m.cfg.AbandonAfter {
					j.cancel() // nobody is waiting for it any more
				}
				continue
			case StatusFailed:
				if now.Sub(finished) < time.Minute {
					continue
				}
			case StatusDone:
				if now.Sub(finished) < m.cfg.TTL || now.Sub(seen) < m.cfg.TTL {
					continue
				}
				// Open file handles keep reading fine after unlink on Linux.
				_ = os.Remove(path)
			}
			delete(m.byID, id)
			if m.byK[j.key] == j {
				delete(m.byK, j.key)
			}
		}
		m.mu.Unlock()
		m.evictIfOverLimit("")
	}
}

// evictIfOverLimit removes the oldest finished files when total disk usage
// exceeds cfg.MaxDiskBytes, keeping keepID untouched so a freshly finished
// download is always available to the caller.
func (m *Manager) evictIfOverLimit(keepID string) {
	if m.cfg.MaxDiskBytes <= 0 {
		return
	}
	type item struct {
		id   string
		key  string
		path string
		size int64
		seen time.Time
	}
	m.mu.Lock()
	defer m.mu.Unlock()

	var total int64
	var done []item
	for id, j := range m.byID {
		j.mu.RLock()
		if j.status == StatusDone {
			total += j.size
			if id != keepID {
				done = append(done, item{
					id: id, key: j.key, path: j.path, size: j.size, seen: j.seen,
				})
			}
		}
		j.mu.RUnlock()
	}
	if total <= m.cfg.MaxDiskBytes {
		return
	}
	sort.Slice(done, func(i, j int) bool { return done[i].seen.Before(done[j].seen) })
	for _, it := range done {
		if total <= m.cfg.MaxDiskBytes {
			break
		}
		_ = os.Remove(it.path)
		delete(m.byID, it.id)
		if m.byK[it.key] != nil && m.byK[it.key].ID == it.id {
			delete(m.byK, it.key)
		}
		total -= it.size
		log.Printf("[jobs] evicted %s (%d bytes) to stay under disk cap", it.id, it.size)
	}
}

func findOutput(prefix string) (string, error) {
	matches, _ := filepath.Glob(prefix + ".*")
	var best string
	var bestSize int64 = -1
	for _, p := range matches {
		base := filepath.Base(p)
		if strings.HasSuffix(base, ".part") || strings.HasSuffix(base, ".ytdl") ||
			strings.Contains(base, ".part-Frag") || strings.Contains(base, ".temp.") {
			continue
		}
		if st, err := os.Stat(p); err == nil && st.Size() > bestSize {
			best, bestSize = p, st.Size()
		}
	}
	if best == "" {
		return "", errors.New("download finished but no output file was produced")
	}
	return best, nil
}

// findSubtitle returns "<prefix>.<lang>.srt", or the VTT yt-dlp leaves behind
// when ffmpeg conversion fails. The language must match exactly: serving another
// track's captions silently would be worse than an error.
func findSubtitle(prefix, lang string) (string, error) {
	for _, ext := range []string{".srt", ".vtt"} {
		if _, err := os.Stat(prefix + "." + lang + ext); err == nil {
			return prefix + "." + lang + ext, nil
		}
	}
	return "", errors.New("no captions were available for this video")
}

func cleanup(prefix string) {
	matches, _ := filepath.Glob(prefix + ".*")
	for _, p := range matches {
		_ = os.Remove(p)
	}
	_ = os.RemoveAll(prefix + "_gallery")
	_ = os.RemoveAll(prefix + "_single")
}

func parseInt(s string) int64 {
	if f, err := strconv.ParseFloat(s, 64); err == nil {
		return int64(f)
	}
	return 0
}

func newID() string {
	b := make([]byte, 12)
	_, _ = rand.Read(b)
	return hex.EncodeToString(b)
}
