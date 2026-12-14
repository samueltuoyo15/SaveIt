package jobs

import (
	"net/http"
	"net/http/httptest"
	"os"
	"os/exec"
	"path/filepath"
	"testing"
	"time"
)

func TestHandleLineParsesProgress(t *testing.T) {
	m := &Manager{}
	j := &Job{}
	if !m.handleLine(j, "SAVEIT_PROGRESS 261120 682263 NA 306799.1 1") {
		t.Fatal("progress line not consumed")
	}
	s := j.Snapshot()
	if s.Done != 261120 || s.Total != 682263 || s.ETA != 1 || s.Part != 1 {
		t.Fatalf("bad snapshot: %+v", s)
	}
	// total missing -> fall back to estimate; NA values must not panic
	m.handleLine(j, "SAVEIT_PROGRESS 300000 NA 900000 NA NA")
	if s := j.Snapshot(); s.Total != 900000 {
		t.Fatalf("estimate fallback failed: %+v", s)
	}
	// counter resets -> second stream of a merge
	m.handleLine(j, "SAVEIT_PROGRESS 1024 50000 NA 1 1")
	if s := j.Snapshot(); s.Part != 2 {
		t.Fatalf("expected part 2, got %+v", s)
	}
	m.handleLine(j, `[Merger] Merging formats into "x.mp4"`)
	if s := j.Snapshot(); s.Phase != "merging" {
		t.Fatalf("expected merging phase, got %+v", s)
	}
}

// End-to-end with the real yt-dlp binary against a local file.
func TestManagerDownloadsAndDedupes(t *testing.T) {
	if _, err := exec.LookPath("yt-dlp"); err != nil {
		t.Skip("yt-dlp not installed")
	}
	if _, err := exec.LookPath("ffmpeg"); err != nil {
		t.Skip("ffmpeg not installed")
	}
	src := t.TempDir()
	clip := filepath.Join(src, "clip.mp4")
	gen := exec.Command("ffmpeg", "-v", "error", "-f", "lavfi", "-i", "testsrc=size=320x240:rate=25",
		"-t", "3", "-c:v", "libx264", "-preset", "ultrafast", clip)
	if out, err := gen.CombinedOutput(); err != nil {
		t.Fatalf("ffmpeg: %v %s", err, out)
	}
	srv := httptest.NewServer(http.FileServer(http.Dir(src)))
	defer srv.Close()

	m, err := NewManager(Config{
		Dir: filepath.Join(t.TempDir(), "dl"), MaxConcurrent: 1,
		JobTimeout: time.Minute, TTL: time.Minute, AbandonAfter: time.Minute,
	})
	if err != nil {
		t.Fatal(err)
	}

	j := m.Start(srv.URL+"/clip.mp4", "best", "My Clip")
	if again := m.Start(srv.URL+"/clip.mp4", "best", "My Clip"); again != j {
		t.Fatal("same url+format should reuse the running job")
	}

	deadline := time.Now().Add(45 * time.Second)
	for {
		s := j.Snapshot()
		if s.Status == StatusFailed {
			t.Fatalf("job failed: %s", s.Error)
		}
		if s.Status == StatusDone {
			break
		}
		if time.Now().After(deadline) {
			t.Fatalf("timed out: %+v", s)
		}
		time.Sleep(100 * time.Millisecond)
	}

	path, name, ok := j.File()
	if !ok || name != "My Clip.mp4" {
		t.Fatalf("File() = %q %q %v", path, name, ok)
	}
	want, _ := os.Stat(clip)
	got, err := os.Stat(path)
	if err != nil || got.Size() != want.Size() {
		t.Fatalf("output size mismatch: %v %v", got, err)
	}
	if again := m.Start(srv.URL+"/clip.mp4", "best", "My Clip"); again != j {
		t.Fatal("finished job should be reused instead of re-downloading")
	}
}

func TestEvictIfOverLimit(t *testing.T) {
	dir := t.TempDir()
	f1 := filepath.Join(dir, "old.mp4")
	f2 := filepath.Join(dir, "new.mp4")
	_ = os.WriteFile(f1, make([]byte, 100), 0o644)
	_ = os.WriteFile(f2, make([]byte, 100), 0o644)

	now := time.Now()
	j1 := &Job{ID: "j1", key: "k1", status: StatusDone, path: f1, size: 100, seen: now.Add(-5 * time.Minute)}
	j2 := &Job{ID: "j2", key: "k2", status: StatusDone, path: f2, size: 100, seen: now}

	m := &Manager{
		cfg:  Config{MaxDiskBytes: 150},
		byID: map[string]*Job{"j1": j1, "j2": j2},
		byK:  map[string]*Job{"k1": j1, "k2": j2},
	}

	m.evictIfOverLimit("j2")

	if _, ok := m.byID["j1"]; ok {
		t.Fatal("oldest job j1 should have been evicted")
	}
	if _, err := os.Stat(f1); !os.IsNotExist(err) {
		t.Fatal("oldest file f1 should have been removed")
	}
	if _, ok := m.byID["j2"]; !ok {
		t.Fatal("newest job j2 should have been kept")
	}
}

func TestSubtitleFilenameCarriesLanguage(t *testing.T) {
	j := &Job{status: StatusDone, path: "/tmp/abc.en.srt", title: "My Video", format: "subs-en"}
	_, name, ok := j.File()
	if !ok {
		t.Fatal("finished job should have a file")
	}
	if name != "My Video.en.srt" {
		t.Errorf("caption filename = %q, want language suffix", name)
	}
}

func TestFindSubtitlePrefersSRT(t *testing.T) {
	prefix := filepath.Join(t.TempDir(), "job")
	for _, ext := range []string{"en.vtt", "en.srt"} {
		if err := os.WriteFile(prefix+"."+ext, []byte("x"), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	got, err := findSubtitle(prefix, "en")
	if err != nil {
		t.Fatal(err)
	}
	if filepath.Ext(got) != ".srt" {
		t.Errorf("findSubtitle picked %q, want the converted SRT", got)
	}
	if _, err := findSubtitle(prefix, "de"); err == nil {
		t.Error("missing captions must return an error")
	}
}
