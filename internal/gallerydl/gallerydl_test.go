package gallerydl

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"slices"
	"testing"
)

func TestParseJSON(t *testing.T) {
	raw := []byte(`[
		[2, {"category": "twitter", "count": 2, "title": "Test Tweet"}],
		[3, "https://pbs.twimg.com/media/photo1.jpg", {"extension": "jpg", "filename": "photo1.jpg", "width": 1200, "height": 800, "filesize": 250000, "user": "testuser"}],
		[3, "https://pbs.twimg.com/media/photo2.jpg", {"extension": "jpg", "filename": "photo2.jpg", "width": 1200, "height": 800, "filesize": 350000}]
	]`)

	info, err := parseJSON(raw, "https://x.com/test/status/123")
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}

	if len(info.Photos) != 2 {
		t.Fatalf("expected 2 photos, got %d", len(info.Photos))
	}

	if info.Author != "testuser" {
		t.Errorf("expected author testuser, got %s", info.Author)
	}

	if info.Title != "Test Tweet" {
		t.Errorf("expected title 'Test Tweet', got %s", info.Title)
	}

	if info.Photos[0].URL != "https://pbs.twimg.com/media/photo1.jpg" {
		t.Errorf("expected photo 1 url, got %s", info.Photos[0].URL)
	}
}

func TestCreateZip(t *testing.T) {
	tmpDir, err := os.MkdirTemp("", "zip_test")
	if err != nil {
		t.Fatal(err)
	}
	defer os.RemoveAll(tmpDir)

	f1 := filepath.Join(tmpDir, "img1.jpg")
	f2 := filepath.Join(tmpDir, "img2.jpg")
	_ = os.WriteFile(f1, []byte("fake image 1"), 0644)
	_ = os.WriteFile(f2, []byte("fake image 2"), 0644)

	zipOut := filepath.Join(tmpDir, "photos.zip")
	if err := CreateZip(zipOut, []string{f1, f2}); err != nil {
		t.Fatalf("CreateZip failed: %v", err)
	}

	fi, err := os.Stat(zipOut)
	if err != nil || fi.Size() == 0 {
		t.Fatalf("zip file not created or empty: %v", err)
	}
}

func TestFetchPhotosDirectFirstAndFallback(t *testing.T) {
	t.Setenv("DATAIMPULSE_PROXY_URL", "http://user:pass@proxy.local:823")
	orig := runGalleryDL
	t.Cleanup(func() { runGalleryDL = orig })

	okJSON := []byte(`[[3, "https://pbs.twimg.com/media/p1.jpg", {"extension": "jpg"}]]`)
	errJSON := []byte(`[[-1, {"error": "HttpError", "message": "403 Forbidden"}]]`)

	var calls [][]string
	runGalleryDL = func(_ context.Context, args []string) ([]byte, string, error) {
		calls = append(calls, args)
		return okJSON, "", nil
	}

	info, err := FetchPhotos(context.Background(), "https://x.com/test/status/1")
	if err != nil {
		t.Fatalf("FetchPhotos direct failed: %v", err)
	}
	if len(calls) != 1 || slices.Contains(calls[0], "--proxy") || len(info.Photos) != 1 {
		t.Fatalf("expected 1 direct call without --proxy, got calls=%v", calls)
	}

	calls = nil
	runGalleryDL = func(_ context.Context, args []string) ([]byte, string, error) {
		calls = append(calls, args)
		if !slices.Contains(args, "--proxy") {
			return errJSON, "", nil
		}
		return okJSON, "", nil
	}

	info, err = FetchPhotos(context.Background(), "https://x.com/test/status/2")
	if err != nil {
		t.Fatalf("FetchPhotos fallback failed: %v", err)
	}
	if len(calls) != 2 || slices.Contains(calls[0], "--proxy") || !slices.Contains(calls[1], "--proxy") || len(info.Photos) != 1 {
		t.Fatalf("expected direct then proxy fallback, got calls=%v", calls)
	}
}

func TestDownloadDirectFirstAndFallback(t *testing.T) {
	t.Setenv("DATAIMPULSE_PROXY_URL", "http://user:pass@proxy.local:823")
	orig := runGalleryDL
	t.Cleanup(func() { runGalleryDL = orig })

	dest := filepath.Join(t.TempDir(), "photos")
	var calls [][]string
	runGalleryDL = func(_ context.Context, args []string) ([]byte, string, error) {
		calls = append(calls, args)
		if !slices.Contains(args, "--proxy") {
			return nil, "403 Forbidden", errors.New("exit 1")
		}
		_ = os.WriteFile(filepath.Join(dest, "img1.jpg"), []byte("ok"), 0o644)
		return nil, "", nil
	}

	files, err := DownloadAll(context.Background(), "https://x.com/test/status/3", dest)
	if err != nil {
		t.Fatalf("DownloadAll fallback failed: %v", err)
	}
	if len(calls) != 2 || slices.Contains(calls[0], "--proxy") || !slices.Contains(calls[1], "--proxy") || len(files) != 1 {
		t.Fatalf("expected direct then proxy fallback with 1 file, got calls=%v files=%v", calls, files)
	}
}
