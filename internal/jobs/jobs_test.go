package jobs

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"net/http"
	"net/http/httptest"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"
	"testing"
	"time"

	"Saveit/internal/formats"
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
	m.handleLine(j, `[ExtractAudio] Destination: /tmp/x.mp3`)
	if s := j.Snapshot(); s.Phase != "converting" {
		t.Fatalf("expected converting phase, got %+v", s)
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

func TestClipValidate(t *testing.T) {
	cases := []struct {
		clip Clip
		ok   bool
	}{
		{Clip{}, true},
		{Clip{End: 30}, true},
		{Clip{Start: 10, End: 30}, true},
		{Clip{Start: 30}, false},
		{Clip{Start: 30, End: 30}, false},
		{Clip{Start: -1, End: 30}, false},
		{Clip{End: 24*60*60 + 1}, false},
		{Clip{GIF: true}, false},
		{Clip{Start: 5, End: 20, GIF: true}, true},
		{Clip{Start: 5, End: 21, GIF: true}, false},
	}
	for _, tc := range cases {
		err := tc.clip.Validate()
		if (err == nil) != tc.ok {
			t.Errorf("Validate(%+v) error = %v, want ok=%v", tc.clip, err, tc.ok)
		}
	}
}

func TestClipSection(t *testing.T) {
	if got := (Clip{}).Section(); got != "" {
		t.Errorf("no clip section = %q, want empty", got)
	}
	if got := (Clip{Start: 30, End: 75}).Section(); got != "*30-75" {
		t.Errorf("clip section = %q, want *30-75", got)
	}
	if got := (Clip{End: 30}).Section(); got != "*0-30" {
		t.Errorf("clip without start = %q, want *0-30", got)
	}
}

func TestJobKeyIncludesClip(t *testing.T) {
	base := jobKey("https://youtu.be/x", "22", Clip{})
	same := jobKey("https://youtu.be/x", "22", Clip{})
	if base != same {
		t.Fatal("identical requests must share a key")
	}
	if got, want := jobKey("https://youtu.be/x", "22", Clip{}), hexKey("https://youtu.be/x\x0022"); got != want {
		t.Errorf("unclipped key changed: %s != %s", got, want)
	}
	a := jobKey("https://youtu.be/x", "22", Clip{Start: 30, End: 60})
	b := jobKey("https://youtu.be/x", "22", Clip{Start: 30, End: 90})
	g := jobKey("https://youtu.be/x", "22", Clip{Start: 30, End: 40, GIF: true})
	v := jobKey("https://youtu.be/x", "22", Clip{Start: 30, End: 40})
	if a == base || b == base || a == b || g == v {
		t.Fatal("clips must get their own job keys")
	}
}

func TestClipFilename(t *testing.T) {
	j := &Job{status: StatusDone, path: "/tmp/abc.mp4", title: "My Video", format: "22", clip: Clip{Start: 30, End: 75}}
	_, name, ok := j.File()
	if !ok {
		t.Fatal("finished job should have a file")
	}
	if name != "My Video (clip 30s-1m15s).mp4" {
		t.Errorf("clip filename = %q", name)
	}

	gj := &Job{status: StatusDone, path: "/tmp/abc.gif", title: "My Video", format: "22", clip: Clip{Start: 5, End: 15, GIF: true}}
	_, gname, ok := gj.File()
	if !ok || gname != "My Video (clip 5s-15s).gif" {
		t.Errorf("gif clip filename = %q (ok=%v)", gname, ok)
	}
}

func TestConvertToGIF(t *testing.T) {
	if _, err := exec.LookPath("ffmpeg"); err != nil {
		t.Skip("ffmpeg not installed")
	}
	dir := t.TempDir()
	prefix := filepath.Join(dir, "job1")
	src := prefix + ".mp4"
	gen := exec.Command("ffmpeg", "-y", "-v", "error", "-f", "lavfi", "-i", "testsrc=duration=1:size=160x120:rate=10", "-pix_fmt", "yuv420p", src)
	if out, err := gen.CombinedOutput(); err != nil {
		t.Fatalf("generate test mp4: %v (%s)", err, out)
	}

	m := &Manager{}
	j := &Job{ID: "job1", clip: Clip{Start: 0, End: 1, GIF: true}}
	got, err := m.convertToGIF(context.Background(), j, prefix, src)
	if err != nil {
		t.Fatalf("convertToGIF: %v", err)
	}
	if filepath.Ext(got) != ".gif" {
		t.Fatalf("got %q, want .gif", got)
	}
	head, err := os.ReadFile(got)
	if err != nil {
		t.Fatal(err)
	}
	if !bytes.HasPrefix(head, []byte("GIF89a")) {
		t.Fatalf("output missing GIF89a header (len=%d)", len(head))
	}
	if _, err := os.Stat(src); !os.IsNotExist(err) {
		t.Fatal("intermediate mp4 should be removed after GIF conversion")
	}
}

func TestClipLabel(t *testing.T) {
	cases := map[int]string{0: "0s", 30: "30s", 75: "1m15s", 3600: "1h00m00s", 3725: "1h02m05s"}
	for sec, want := range cases {
		if got := clipLabel(sec); got != want {
			t.Errorf("clipLabel(%d) = %q, want %q", sec, got, want)
		}
	}
}

func hexKey(s string) string {
	sum := sha256.Sum256([]byte(s))
	return hex.EncodeToString(sum[:])
}

// Converted audio formats fetch the best audio stream, run ffmpeg and come out
// as an mp3 or m4a file. Clipping is combined so both options are covered.
func TestManagerConvertsAudio(t *testing.T) {
	for _, bin := range []string{"yt-dlp", "ffmpeg", "ffprobe"} {
		if _, err := exec.LookPath(bin); err != nil {
			t.Skipf("%s not installed", bin)
		}
	}
	src := t.TempDir()
	song := filepath.Join(src, "song.mp4")
	gen := exec.Command("ffmpeg", "-v", "error",
		"-f", "lavfi", "-i", "testsrc=size=160x120:rate=25",
		"-f", "lavfi", "-i", "sine=frequency=440:sample_rate=44100",
		"-t", "4", "-c:v", "libx264", "-preset", "ultrafast", "-c:a", "aac", "-shortest", song)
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

	for _, tc := range []struct {
		format, wantExt, wantCodec string
	}{
		{formats.AudioMP3Format, "mp3", "codec_name=mp3"},
		{formats.AudioM4AFormat, "m4a", "codec_name=aac"},
	} {
		t.Run(tc.wantExt, func(t *testing.T) {
			j := m.StartClip(srv.URL+"/song.mp4", tc.format, "Song", Clip{Start: 1, End: 3})

			deadline := time.Now().Add(60 * time.Second)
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
			if !ok || name != "Song (clip 1s-3s)."+tc.wantExt {
				t.Fatalf("File() = %q %q %v", path, name, ok)
			}
			if filepath.Ext(path) != "."+tc.wantExt {
				t.Fatalf("converted file has extension %q, want .%s", filepath.Ext(path), tc.wantExt)
			}
			probe, err := exec.Command("ffprobe", "-v", "error",
				"-show_entries", "stream=codec_name,codec_type", "-of", "default=nw=1", path).CombinedOutput()
			if err != nil {
				t.Fatalf("ffprobe: %v %s", err, probe)
			}
			out := string(probe)
			if !strings.Contains(out, tc.wantCodec) || !strings.Contains(out, "codec_type=audio") {
				t.Fatalf("converted output is not %s audio: %s", tc.wantCodec, out)
			}
			if strings.Contains(out, "codec_type=video") {
				t.Fatalf("converted audio still carries video: %s", out)
			}
		})
	}
}

// A clip job passes the range through to yt-dlp and names the file.
func TestManagerClipDownload(t *testing.T) {
	for _, bin := range []string{"yt-dlp", "ffmpeg", "ffprobe"} {
		if _, err := exec.LookPath(bin); err != nil {
			t.Skipf("%s not installed", bin)
		}
	}
	src := t.TempDir()
	video := filepath.Join(src, "clip.mp4")
	gen := exec.Command("ffmpeg", "-v", "error", "-f", "lavfi", "-i", "testsrc=size=320x240:rate=25",
		"-t", "6", "-g", "10", "-c:v", "libx264", "-preset", "ultrafast", video)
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

	j := m.StartClip(srv.URL+"/clip.mp4", "best", "My Clip", Clip{Start: 1, End: 3})
	if again := m.StartClip(srv.URL+"/clip.mp4", "best", "My Clip", Clip{Start: 1, End: 3}); again != j {
		t.Fatal("same range should reuse the job")
	}
	other := m.StartClip(srv.URL+"/clip.mp4", "best", "My Clip", Clip{Start: 2, End: 3})
	if other == j {
		t.Fatal("a different range must get its own job")
	}
	m.Cancel(other.ID)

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
	if !ok || name != "My Clip (clip 1s-3s).mp4" {
		t.Fatalf("File() = %q %q %v", path, name, ok)
	}
	out, err := exec.Command("ffprobe", "-v", "error", "-show_entries", "format=duration",
		"-of", "default=nw=1:nk=1", path).Output()
	if err != nil {
		t.Fatalf("ffprobe: %v", err)
	}
	dur, err := strconv.ParseFloat(strings.TrimSpace(string(out)), 64)
	if err != nil {
		t.Fatalf("duration %q: %v", out, err)
	}
	if dur < 0.8 || dur > 3.6 {
		t.Fatalf("clip duration %.2fs, want about 2s", dur)
	}
}
