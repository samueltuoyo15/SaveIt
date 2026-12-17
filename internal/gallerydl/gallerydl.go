package gallerydl

import (
	"archive/zip"
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"time"

	"Saveit/utils"
)

type PhotoItem struct {
	Index    int    `json:"index"`
	URL      string `json:"url"`
	Ext      string `json:"ext"`
	Width    int    `json:"width,omitempty"`
	Height   int    `json:"height,omitempty"`
	Filesize int64  `json:"filesize,omitempty"`
	Filename string `json:"filename,omitempty"`
}

type GalleryInfo struct {
	Title     string      `json:"title"`
	Author    string      `json:"author"`
	Thumbnail string      `json:"thumbnail"`
	URL       string      `json:"url"`
	Photos    []PhotoItem `json:"photos"`
}

func proxyArgs() []string {
	if p := strings.TrimSpace(os.Getenv("YTDLP_PROXY_URL")); p != "" {
		return []string{"--proxy", p}
	}
	if p := strings.TrimSpace(os.Getenv("DATAIMPULSE_PROXY_URL")); p != "" {
		return []string{"--proxy", p}
	}
	return nil
}

func cookieArgs() []string {
	if path := strings.TrimSpace(os.Getenv("COOKIES_FILE")); path != "" {
		if _, err := os.Stat(path); err == nil {
			return []string{"--cookies", path}
		}
	}
	defaultPath := filepath.Join(os.TempDir(), "saveit_cookies.txt")
	if _, err := os.Stat(defaultPath); err == nil {
		return []string{"--cookies", defaultPath}
	}
	return nil
}

func commonArgs() []string {
	args := []string{"--no-skip", "--no-part"}
	args = append(args, cookieArgs()...)
	return args
}

// runGalleryDL is replaceable in tests so we can verify direct-first and proxy fallback.
var runGalleryDL = func(ctx context.Context, args []string) ([]byte, string, error) {
	cmd := exec.CommandContext(ctx, "gallery-dl", args...)
	utils.KillGroup(cmd)
	var stdout, stderr bytes.Buffer
	cmd.Stdout = &stdout
	cmd.Stderr = &stderr
	err := cmd.Run()
	return stdout.Bytes(), strings.TrimSpace(stderr.String()), err
}

// FetchPhotos queries gallery-dl for image items in a post, trying direct
// first and falling back to the configured proxy only on failure.
func FetchPhotos(ctx context.Context, mediaURL string) (*GalleryInfo, error) {
	baseArgs := append([]string{"-j"}, commonArgs()...)

	tryFetch := func(callCtx context.Context, proxy []string) (*GalleryInfo, error) {
		args := append(append([]string{}, baseArgs...), proxy...)
		args = append(args, "--", mediaURL)
		stdout, stderr, err := runGalleryDL(callCtx, args)
		if err != nil {
			if callCtx.Err() != nil {
				return nil, errors.New("timed out fetching photo info")
			}
			if stderr == "" {
				stderr = "no photos found at this link"
			}
			return nil, errors.New(cleanGalleryError(stderr))
		}
		return parseJSON(stdout, mediaURL)
	}

	proxy := proxyArgs()
	if len(proxy) > 0 {
		directCtx, cancel := context.WithTimeout(ctx, 8*time.Second)
		info, err := tryFetch(directCtx, nil)
		cancel()
		if err == nil {
			return info, nil
		}
		if ctx.Err() != nil {
			return nil, errors.New("timed out fetching photo info")
		}
		log.Printf("[gallery-dl] direct info fetch failed (%v), falling back to proxy", err)
		return tryFetch(ctx, proxy)
	}
	return tryFetch(ctx, nil)
}

func parseJSON(data []byte, mediaURL string) (*GalleryInfo, error) {
	var raw [][]any
	if err := json.Unmarshal(data, &raw); err != nil {
		return nil, errors.New("could not parse photo gallery information")
	}

	info := &GalleryInfo{URL: mediaURL}
	idx := 1
	var extractorErr string

	for _, item := range raw {
		if len(item) < 2 {
			continue
		}
		code, ok := item[0].(float64)
		if !ok {
			continue
		}

		// Message type -1 carries extractor errors even when exit status is 0.
		if int(code) == -1 {
			if meta, ok := item[1].(map[string]any); ok {
				if msg, ok := meta["message"].(string); ok && msg != "" {
					extractorErr = msg
				}
			}
			continue
		}

		if int(code) == 2 && len(item) >= 2 {
			if meta, ok := item[1].(map[string]any); ok {
				if info.Title == "" {
					if t, ok := meta["title"].(string); ok && t != "" {
						info.Title = t
					}
				}
				if info.Author == "" {
					if u, ok := meta["user"].(string); ok && u != "" {
						info.Author = u
					} else if a, ok := meta["author"].(string); ok && a != "" {
						info.Author = a
					}
				}
			}
			continue
		}

		// Message type 3 in gallery-dl represents a resolved media item
		if int(code) == 3 && len(item) >= 3 {
			imgURL, _ := item[1].(string)
			meta, _ := item[2].(map[string]any)
			if imgURL == "" {
				continue
			}

			p := PhotoItem{
				Index: idx,
				URL:   imgURL,
				Ext:   "jpg",
			}

			if meta != nil {
				if ext, ok := meta["extension"].(string); ok && ext != "" {
					p.Ext = strings.ToLower(ext)
				}
				if fn, ok := meta["filename"].(string); ok {
					p.Filename = fn
				}
				if w, ok := meta["width"].(float64); ok {
					p.Width = int(w)
				}
				if h, ok := meta["height"].(float64); ok {
					p.Height = int(h)
				}
				if sz, ok := meta["filesize"].(float64); ok {
					p.Filesize = int64(sz)
				}
				if info.Title == "" {
					if t, ok := meta["title"].(string); ok && t != "" {
						info.Title = t
					} else if desc, ok := meta["description"].(string); ok && desc != "" {
						info.Title = desc
					}
				}
				if info.Author == "" {
					if u, ok := meta["user"].(string); ok {
						info.Author = u
					} else if a, ok := meta["author"].(string); ok {
						info.Author = a
					} else if a, ok := meta["artist"].(string); ok {
						info.Author = a
					}
				}
			}

			if info.Thumbnail == "" {
				info.Thumbnail = imgURL
			}

			info.Photos = append(info.Photos, p)
			idx++
		}
	}

	if len(info.Photos) == 0 {
		if extractorErr != "" {
			return nil, errors.New(cleanGalleryError(extractorErr))
		}
		return nil, errors.New("no photos found at this link")
	}

	if info.Title == "" {
		info.Title = fmt.Sprintf("Photo post (%d images)", len(info.Photos))
	}

	return info, nil
}

func downloadMedia(ctx context.Context, mediaURL, destDir string, extraArgs ...string) ([]string, error) {
	tryDownload := func(proxy []string) ([]string, error) {
		_ = os.RemoveAll(destDir)
		if err := os.MkdirAll(destDir, 0o755); err != nil {
			return nil, err
		}

		args := append([]string{"--directory", destDir, "--no-mtime"}, extraArgs...)
		args = append(args, commonArgs()...)
		args = append(args, proxy...)
		args = append(args, "--", mediaURL)

		_, stderr, err := runGalleryDL(ctx, args)
		if err != nil {
			log.Printf("[gallery-dl] download failed: %s", stderr)
			return nil, errors.New(cleanGalleryError(stderr))
		}

		var files []string
		_ = filepath.Walk(destDir, func(path string, fi os.FileInfo, walkErr error) error {
			if walkErr == nil && !fi.IsDir() && fi.Size() > 0 {
				files = append(files, path)
			}
			return nil
		})
		if len(files) == 0 {
			return nil, errors.New("failed to save photos")
		}
		return files, nil
	}

	files, err := tryDownload(nil)
	if err == nil {
		return files, nil
	}
	if proxy := proxyArgs(); len(proxy) > 0 && ctx.Err() == nil {
		log.Printf("[gallery-dl] direct download failed (%v), falling back to proxy", err)
		return tryDownload(proxy)
	}
	return nil, err
}

// DownloadAll fetches all gallery photos to destDir.
func DownloadAll(ctx context.Context, mediaURL, destDir string) ([]string, error) {
	return downloadMedia(ctx, mediaURL, destDir)
}

// DownloadSingle fetches a specific photo by index (1-based) to destDir.
func DownloadSingle(ctx context.Context, mediaURL string, index int, destDir string) (string, error) {
	files, err := downloadMedia(ctx, mediaURL, destDir, "--range", fmt.Sprintf("%d", index))
	if err != nil {
		return "", err
	}
	return files[0], nil
}

// CreateZip packages files into a target zip archive without re-compressing
// already-compressed media. Any partial archive is removed on error.
func CreateZip(zipPath string, files []string) (retErr error) {
	zFile, err := os.Create(zipPath)
	if err != nil {
		return err
	}
	defer func() {
		if retErr != nil {
			_ = zFile.Close()
			_ = os.Remove(zipPath)
		}
	}()

	zw := zip.NewWriter(zFile)
	usedNames := make(map[string]int, len(files))

	for _, fPath := range files {
		if err := addFileToZip(zw, fPath, uniqueZipName(filepath.Base(fPath), usedNames)); err != nil {
			_ = zw.Close()
			return err
		}
	}

	if err := zw.Close(); err != nil {
		return err
	}
	return zFile.Close()
}

func addFileToZip(zw *zip.Writer, fPath, name string) error {
	f, err := os.Open(fPath)
	if err != nil {
		return err
	}
	defer f.Close()

	w, err := zw.CreateHeader(&zip.FileHeader{
		Name:   name,
		Method: zip.Store,
	})
	if err != nil {
		return err
	}
	_, err = io.Copy(w, f)
	return err
}

func uniqueZipName(base string, used map[string]int) string {
	used[base]++
	if used[base] == 1 {
		return base
	}
	ext := filepath.Ext(base)
	stem := strings.TrimSuffix(base, ext)
	for n := used[base]; ; n++ {
		candidate := fmt.Sprintf("%s-%d%s", stem, n, ext)
		if used[candidate] == 0 {
			used[candidate] = 1
			return candidate
		}
	}
}

func cleanGalleryError(errStr string) string {
	lower := strings.ToLower(errStr)
	switch {
	case strings.Contains(lower, "404") || strings.Contains(lower, "not found"):
		return "This post or photo was not found or has been deleted."
	case strings.Contains(lower, "403") || strings.Contains(lower, "forbidden") || strings.Contains(lower, "login"):
		return "This post is private or requires an account login."
	case strings.Contains(lower, "no suitable extractor"):
		return "This site is not currently supported for photo downloads."
	}
	return "Could not download photos from this link."
}
