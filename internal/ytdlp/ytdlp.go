package ytdlp

import (
	"bytes"
	"context"
	"crypto/rand"
	"errors"
	"fmt"
	"log"
	"math/big"
	"net/url"
	"os"
	"os/exec"
	"regexp"
	"strconv"
	"strings"
	"time"

	"Saveit/utils"
)

// ProgressPrefix marks our machine-readable progress lines on yt-dlp's output.
const ProgressPrefix = "SAVEIT_PROGRESS "

const progressTemplate = "download:" + ProgressPrefix +
	"%(progress.downloaded_bytes)s %(progress.total_bytes)s %(progress.total_bytes_estimate)s " +
	"%(progress.speed)s %(progress.eta)s"

// concurrentFragments is deliberately modest. The old value (up to 64) gave each
// download dozens of threads and buffers, and a couple of parallel downloads were
// enough to get yt-dlp OOM-killed ("signal: killed") on a small container.
func concurrentFragments() string {
	if v, err := strconv.Atoi(os.Getenv("YTDLP_CONCURRENT_FRAGMENTS")); err == nil && v > 0 && v <= 32 {
		return strconv.Itoa(v)
	}
	return "4"
}

func commonArgs() []string {
	args := append(append([]string{}, jsRuntimeArgs()...), cookieArgs()...)
	args = append(args, potArgs()...)
	return append(args,
		"--remote-components", "ejs:github",
		"--no-playlist",
		"--no-warnings",
		// No --user-agent override: yt-dlp sends the right one per YouTube client, and a
		// stale fixed browser string (worse, mismatched with cookies) looks like a bot.
		"--add-headers", "Accept-Language:en-US,en;q=0.9",
		"--no-check-certificates",
	)
}

func primaryProxyURL() string {
	if p := strings.TrimSpace(os.Getenv("YTDLP_PROXY_URL")); p != "" {
		return p
	}
	if p := strings.TrimSpace(os.Getenv("DATAIMPULSE_PROXY_URL")); p != "" {
		return p
	}
	return ""
}

// StickyProxyURL pins a Proxy-Cheap rotating gateway URL to a fresh 10-minute
// sticky session so all requests in a single yt-dlp/ffmpeg run share one IP.
// Non-Proxy-Cheap URLs or URLs that already carry a session are returned as-is.
func StickyProxyURL(rawProxy string) string {
	if rawProxy == "" {
		return ""
	}
	u, err := url.Parse(rawProxy)
	if err != nil || u.User == nil {
		return rawProxy
	}
	host := strings.ToLower(u.Hostname())
	if host != "proxy-cheap.com" && !strings.HasSuffix(host, ".proxy-cheap.com") {
		return rawProxy
	}
	pass, hasPass := u.User.Password()
	if !hasPass || strings.Contains(pass, "_session-") {
		return rawProxy
	}
	n, err := rand.Int(rand.Reader, big.NewInt(90000000))
	if err != nil {
		return rawProxy
	}
	sessionID := 10000000 + n.Int64()
	u.User = url.UserPassword(u.User.Username(), fmt.Sprintf("%s_session-%d_ttl-10", pass, sessionID))
	return u.String()
}

// PrimaryProxyURL returns a fresh sticky URL for the primary lookup proxy.
func PrimaryProxyURL() string {
	return StickyProxyURL(primaryProxyURL())
}

func proxyArgs() []string {
	if p := PrimaryProxyURL(); p != "" {
		return []string{"--proxy", p}
	}
	return nil
}

// DownloadProxyURL returns the primary proxy for media downloads, preferring
// YTDLP_DOWNLOAD_PROXY_URL (unmetered static ISP) when configured.
func DownloadProxyURL() string {
	if p := strings.TrimSpace(os.Getenv("YTDLP_DOWNLOAD_PROXY_URL")); p != "" {
		return StickyProxyURL(p)
	}
	if strings.ToLower(strings.TrimSpace(os.Getenv("YTDLP_PROXY_DOWNLOADS"))) == "true" {
		return StickyProxyURL(primaryProxyURL())
	}
	return ""
}

// FallbackProxyURL returns a fresh sticky rotating proxy URL when a separate
// static YTDLP_DOWNLOAD_PROXY_URL is configured alongside YTDLP_PROXY_URL.
func FallbackProxyURL() string {
	dl := strings.TrimSpace(os.Getenv("YTDLP_DOWNLOAD_PROXY_URL"))
	rot := primaryProxyURL()
	if dl == "" || rot == "" || dl == rot {
		return ""
	}
	return StickyProxyURL(rot)
}

func downloadProxyArgs() []string {
	if p := DownloadProxyURL(); p != "" {
		return []string{"--proxy", p}
	}
	return nil
}

// ProxyDownloadsEnabled reports whether media downloads can fall back to a proxy.
func ProxyDownloadsEnabled() bool {
	return DownloadProxyURL() != ""
}

// IsYouTubeURL reports whether rawURL points to YouTube (which blocks
// datacenter IPs on media downloads).
func IsYouTubeURL(rawURL string) bool {
	u, err := url.Parse(rawURL)
	if err != nil {
		return false
	}
	host := strings.ToLower(u.Hostname())
	return host == "youtube.com" || strings.HasSuffix(host, ".youtube.com") ||
		host == "youtu.be" || strings.HasSuffix(host, ".youtu.be")
}

func fetchInfoArgs() []string {
	return append([]string{
		"-j",
		"--skip-download",
		"--socket-timeout", "10",
		"--retries", "1",
		"--extractor-retries", "1",
	}, commonArgs()...)
}

func execFetchInfo(ctx context.Context, videoURL, proxyURL string) ([]byte, error) {
	args := fetchInfoArgs()
	if proxyURL != "" {
		localProxy, closeBridge := StartProxyBridge(proxyURL)
		defer closeBridge()
		args = append(args, "--proxy", localProxy)
	}
	args = append(args, "--", videoURL)
	cmd := exec.CommandContext(ctx, "yt-dlp", args...)
	utils.KillGroup(cmd)
	var stderr bytes.Buffer
	cmd.Stderr = &stderr
	out, err := cmd.Output()
	if err != nil {
		if ctx.Err() != nil {
			return nil, errors.New("timed out fetching video info")
		}
		return nil, errors.New(lastErrorLine(stderr.String()))
	}
	return out, nil
}

// IsTerminalErr reports errors that will not change by switching to another proxy IP.
func IsTerminalErr(err error) bool {
	if err == nil {
		return false
	}
	switch err.Error() {
	case "This video is private.",
		"This video is age-restricted and can't be downloaded.",
		"This post is restricted or not available in all regions.",
		"This video is unavailable or has been removed.",
		"This link format is not supported or the post is private.",
		"No video was found at this link. It might be a photo post, carousel, or text update.",
		"That quality is no longer available. Fetch the formats again and pick another.":
		return true
	}
	return false
}

func FetchInfo(ctx context.Context, videoURL string) ([]byte, error) {
	rotBase := primaryProxyURL()
	staticBase := strings.TrimSpace(os.Getenv("YTDLP_DOWNLOAD_PROXY_URL"))
	if rotBase == "" && staticBase == "" {
		return execFetchInfo(ctx, videoURL, "")
	}

	if IsYouTubeURL(videoURL) {
		if staticBase != "" && staticBase != rotBase {
			staticCtx, staticCancel := context.WithTimeout(ctx, 16*time.Second)
			out, err := execFetchInfo(staticCtx, videoURL, StickyProxyURL(staticBase))
			staticCancel()
			if err == nil && len(out) > 0 {
				return out, nil
			}
			if ctx.Err() != nil || IsTerminalErr(err) || rotBase == "" {
				return nil, err
			}
			log.Printf("[yt-dlp] static proxy info fetch failed (%v), falling back to rotating proxy", err)
		}
	} else {
		directCtx, directCancel := context.WithTimeout(ctx, 8*time.Second)
		out, err := execFetchInfo(directCtx, videoURL, "")
		directCancel()
		if err == nil && len(out) > 0 {
			return out, nil
		}
		if ctx.Err() != nil || IsTerminalErr(err) {
			return nil, err
		}
		log.Printf("[yt-dlp] direct info fetch failed (%v), falling back to proxy", err)
	}

	if rotBase == "" {
		rotBase = staticBase
	}

	// Rotating residential pools can hand out a flagged or stalled exit IP;
	// capping each attempt lets us fail fast and rotate to a fresh sticky IP
	// instead of letting one hung exit node consume the whole lookup budget.
	const (
		maxProxyAttempts  = 3
		perAttemptTimeout = 25 * time.Second
	)
	var out []byte
	var err error
	for attempt := 1; attempt <= maxProxyAttempts; attempt++ {
		attemptCtx, attemptCancel := context.WithTimeout(ctx, perAttemptTimeout)
		out, err = execFetchInfo(attemptCtx, videoURL, StickyProxyURL(rotBase))
		attemptCancel()
		if err == nil && len(out) > 0 {
			return out, nil
		}
		if ctx.Err() != nil || IsTerminalErr(err) || attempt == maxProxyAttempts {
			break
		}
		log.Printf("[yt-dlp] proxy info attempt %d/%d failed (%v), retrying with fresh IP", attempt, maxProxyAttempts, err)
	}
	// If a non-YouTube lookup failed on the rotating proxy (e.g. quota exhausted / 401),
	// try the static proxy as a last resort before failing the request.
	if !IsYouTubeURL(videoURL) && staticBase != "" && staticBase != rotBase && ctx.Err() == nil && !IsTerminalErr(err) {
		log.Printf("[yt-dlp] rotating proxy info failed (%v), falling back to static proxy", err)
		staticCtx, staticCancel := context.WithTimeout(ctx, 16*time.Second)
		out, staticErr := execFetchInfo(staticCtx, videoURL, StickyProxyURL(staticBase))
		staticCancel()
		if staticErr == nil && len(out) > 0 {
			return out, nil
		}
		err = staticErr
	}
	return nil, err
}

// DownloadOpts describes one media download job. Section, when set, is a
// yt-dlp --download-sections value such as "*30-75" that cuts the output to a
// time range while downloading. AudioFormat, when set ("mp3" or "m4a"), makes
// yt-dlp fetch the best audio stream and convert it with ffmpeg instead of
// using FormatID as a selector.
type DownloadOpts struct {
	URL         string
	FormatID    string
	OutTemplate string
	Section     string
	AudioFormat string
	UseProxy    bool
	ProxyURL    string // explicit proxy override; when empty and UseProxy is true, uses DownloadProxyURL()
}

// DownloadArgs builds the yt-dlp arguments for a background download job.
func DownloadArgs(o DownloadOpts) []string {
	selector := o.FormatID
	if o.AudioFormat != "" {
		selector = "bestaudio/best"
	}
	args := []string{
		"-f", selector,
		"--concurrent-fragments", concurrentFragments(),
		"--no-mtime",
		"--retries", "5",
		"--fragment-retries", "5",
		"--http-chunk-size", "10M",
		"--newline",
		"--progress",
		"--progress-delta", "0.5",
		"--progress-template", progressTemplate,
		"-o", o.OutTemplate,
	}
	if o.Section != "" {
		args = append(args, "--download-sections", o.Section)
		if o.AudioFormat == "" {
			ffOut := "ffmpeg_o:-avoid_negative_ts make_zero"
			if o.FormatID != "249" && o.FormatID != "250" && o.FormatID != "251" {
				ffOut += " -movflags +faststart"
			}
			args = append(args, "--downloader-args", ffOut)
		}
	}
	if o.AudioFormat != "" {
		args = append(args, "--extract-audio", "--audio-format", o.AudioFormat, "--audio-quality", "0")
		// Stream-copied cuts on WebM/Opus land on cluster boundaries and can
		// include several extra seconds. The output is re-encoded anyway, so
		// let yt-dlp make the cut exact when a converted job is also clipped.
		if o.Section != "" {
			args = append(args, "--force-keyframes-at-cuts")
		}
	}
	if o.AudioFormat == "" && strings.Contains(o.FormatID, "+") {
		args = append(args, "--merge-output-format", "mp4")
	}
	args = append(args, commonArgs()...)
	if o.ProxyURL != "" {
		args = append(args, "--proxy", o.ProxyURL)
	} else if o.UseProxy {
		args = append(args, downloadProxyArgs()...)
	}
	return append(args, "--", o.URL)
}

// SubtitleArgs builds yt-dlp arguments for fetching one caption track as SRT.
// No media is downloaded; ffmpeg converts whatever the site serves (usually
// VTT) so the file opens in every player and phone.
func SubtitleArgs(videoURL, lang string, auto bool, outTemplate string, useProxy bool) []string {
	args := []string{
		"--skip-download",
		"--sub-langs", lang,
		"--sub-format", "srt/vtt/best",
		"--convert-subs", "srt",
		"--retries", "3",
		"-o", outTemplate,
	}
	if auto {
		args = append(args, "--write-auto-subs")
	} else {
		args = append(args, "--write-subs")
	}
	args = append(args, commonArgs()...)
	if useProxy {
		args = append(args, proxyArgs()...)
	}
	return append(args, "--", videoURL)
}

var errPrefix = regexp.MustCompile(`^ERROR:\s*(\[[^\]]+\]\s*)?([A-Za-z0-9_-]+:\s*)?`)

// CleanError turns a raw yt-dlp "ERROR: [youtube] abc: Video unavailable" line
// into something presentable to users.
func CleanError(line string) string {
	msg := strings.TrimSpace(errPrefix.ReplaceAllString(line, ""))
	lower := strings.ToLower(msg)
	switch {
	case strings.Contains(lower, "no video formats found"), strings.Contains(lower, "no video could be found"):
		return "No video was found at this link. It might be a photo post, carousel, or text update."
	case strings.Contains(lower, "sign in to confirm"), strings.Contains(lower, "not a bot"), strings.Contains(lower, "account authentication is required"), strings.Contains(lower, "login required"):
		return "This platform requires account authentication or is blocking automated requests."
	case strings.Contains(lower, "unsupported url"):
		return "This link format is not supported or the post is private."
	case strings.Contains(lower, "private"):
		return "This video is private."
	case strings.Contains(lower, "age-restricted"), strings.Contains(lower, "confirm your age"):
		return "This video is age-restricted and can't be downloaded."
	case strings.Contains(lower, "content isn't available"), strings.Contains(lower, "certain audiences"):
		return "This post is restricted or not available in all regions."
	case strings.Contains(lower, "requested format is not available"):
		return "That quality is no longer available. Fetch the formats again and pick another."
	case strings.Contains(lower, "unable to connect to proxy"), strings.Contains(lower, "tunnel connection failed"), strings.Contains(lower, "proxyerror"):
		return "Connection to the download server dropped. Please try again."
	case strings.Contains(lower, "ffmpeg exited with code"):
		return "Download stream was interrupted. Please try again."
	case strings.Contains(lower, "unavailable"), strings.Contains(lower, "removed"), strings.Contains(lower, "404"):
		return "This video is unavailable or has been removed."
	}
	if msg == "" {
		return "Could not process this video. Check the link and try again."
	}
	if len(msg) > 200 {
		msg = msg[:200] + "…"
	}
	return msg
}

func lastErrorLine(stderr string) string {
	lines := strings.Split(strings.TrimSpace(stderr), "\n")
	for i := len(lines) - 1; i >= 0; i-- {
		if strings.HasPrefix(lines[i], "ERROR:") {
			log.Printf("[yt-dlp] %s", lines[i])
			return CleanError(lines[i])
		}
	}
	if len(lines) > 0 && lines[len(lines)-1] != "" {
		log.Printf("[yt-dlp] failed without ERROR line: %s", lines[len(lines)-1])
	}
	return CleanError("")
}
