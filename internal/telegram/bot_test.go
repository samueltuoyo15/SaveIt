package telegram

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"sync"
	"testing"
	"time"

	"Saveit/internal/jobs"
)

// fakeAPI is a stand-in for api.telegram.org. It hands out queued updates on
// getUpdates and records every other call, including uploaded file bytes.
type fakeAPI struct {
	t       *testing.T
	srv     *httptest.Server
	updates chan []json.RawMessage

	mu     sync.Mutex
	calls  []call
	nextID int
	status map[string]int // method -> HTTP status to fail with
}

type call struct {
	method string
	params map[string]string
	file   []byte
}

func newFakeAPI(t *testing.T) *fakeAPI {
	f := &fakeAPI{t: t, updates: make(chan []json.RawMessage, 16), nextID: 100, status: map[string]int{}}
	f.srv = httptest.NewServer(http.HandlerFunc(f.serve))
	t.Cleanup(f.srv.Close)
	return f
}

func (f *fakeAPI) serve(w http.ResponseWriter, r *http.Request) {
	method := r.URL.Path[strings.LastIndex(r.URL.Path, "/")+1:]
	if !strings.HasPrefix(r.URL.Path, "/bot"+testToken+"/") {
		http.Error(w, `{"ok":false,"description":"Unauthorized"}`, http.StatusUnauthorized)
		return
	}
	c := call{method: method, params: map[string]string{}}
	if strings.HasPrefix(r.Header.Get("Content-Type"), "multipart/") {
		mr, err := r.MultipartReader()
		if err != nil {
			f.t.Errorf("%s: bad multipart: %v", method, err)
			return
		}
		for {
			p, err := mr.NextPart()
			if err != nil {
				break
			}
			b, _ := io.ReadAll(p)
			if p.FileName() != "" {
				c.file = b
				c.params[p.FormName()] = p.FileName()
			} else {
				c.params[p.FormName()] = string(b)
			}
		}
	} else {
		var body map[string]any
		_ = json.NewDecoder(r.Body).Decode(&body)
		if v, exists := body["reply_markup"]; exists && v == nil {
			w.WriteHeader(http.StatusBadRequest)
			fmt.Fprint(w, `{"ok":false,"error_code":400,"description":"Bad Request: object expected as reply markup"}`)
			return
		}
		for k, v := range body {
			if s, ok := v.(string); ok {
				c.params[k] = s
			} else {
				b, _ := json.Marshal(v)
				c.params[k] = string(b)
			}
		}
	}

	f.mu.Lock()
	code := f.status[method]
	f.mu.Unlock()
	if code != 0 {
		w.WriteHeader(code)
		fmt.Fprintf(w, `{"ok":false,"error_code":%d,"description":"Conflict: terminated by other getUpdates request"}`, code)
		if method == "getUpdates" {
			f.record(c)
		}
		return
	}

	if method == "getUpdates" {
		f.record(c)
		select {
		case batch := <-f.updates:
			json.NewEncoder(w).Encode(map[string]any{"ok": true, "result": batch})
		case <-time.After(20 * time.Millisecond):
			fmt.Fprint(w, `{"ok":true,"result":[]}`)
		case <-r.Context().Done():
		}
		return
	}

	f.mu.Lock()
	f.calls = append(f.calls, c)
	f.nextID++
	id := f.nextID
	f.mu.Unlock()
	if method == "sendMessage" || strings.HasPrefix(method, "send") {
		fmt.Fprintf(w, `{"ok":true,"result":{"message_id":%d}}`, id)
		return
	}
	fmt.Fprint(w, `{"ok":true,"result":true}`)
}

func (f *fakeAPI) record(c call) {
	f.mu.Lock()
	f.calls = append(f.calls, c)
	f.mu.Unlock()
}

// push queues one update. Each gets a fresh update_id.
func (f *fakeAPI) push(update string) {
	f.updates <- []json.RawMessage{json.RawMessage(update)}
}

// waitFor blocks until a recorded call matches, and returns it.
func (f *fakeAPI) waitFor(desc string, match func(call) bool) call {
	f.t.Helper()
	deadline := time.Now().Add(3 * time.Second)
	for time.Now().Before(deadline) {
		f.mu.Lock()
		for _, c := range f.calls {
			if match(c) {
				f.mu.Unlock()
				return c
			}
		}
		f.mu.Unlock()
		time.Sleep(5 * time.Millisecond)
	}
	f.mu.Lock()
	defer f.mu.Unlock()
	var got []string
	for _, c := range f.calls {
		if c.method != "getUpdates" {
			got = append(got, fmt.Sprintf("%s %v", c.method, c.params))
		}
	}
	f.t.Fatalf("no call matching %q; calls:\n%s", desc, strings.Join(got, "\n"))
	return call{}
}

// said waits for a message (sent or edited) whose text contains want.
func (f *fakeAPI) said(want string) call {
	f.t.Helper()
	return f.waitFor("text containing "+want, func(c call) bool {
		return (c.method == "sendMessage" || c.method == "editMessageText") && strings.Contains(c.params["text"], want)
	})
}

func (f *fakeAPI) count(method string) int {
	f.mu.Lock()
	defer f.mu.Unlock()
	n := 0
	for _, c := range f.calls {
		if c.method == method {
			n++
		}
	}
	return n
}

const testToken = "123:abc"

var updateID = 0

func privateText(chat int64, text string) string {
	updateID++
	b, _ := json.Marshal(text)
	return fmt.Sprintf(`{"update_id":%d,"message":{"message_id":1,"chat":{"id":%d,"type":"private"},"text":%s}}`, updateID, chat, b)
}

func tap(chat int64, data string) string {
	updateID++
	return fmt.Sprintf(`{"update_id":%d,"callback_query":{"id":"cb%d","data":%q,"message":{"message_id":7,"chat":{"id":%d,"type":"private"}}}}`, updateID, updateID, data, chat)
}

const videoInfo = `{"title":"Big Buck Bunny","author":"Blender","formats":[
	{"format_id":"137+140","label":"1080p MP4 48 MB","ext":"mp4","filesize":50331648},
	{"format_id":"140","label":"Audio only (M4A 129k) 4 MB","ext":"m4a","filesize":4194304}]}`

func startBot(t *testing.T, api *fakeAPI, cfg Config) *Bot {
	t.Helper()
	cfg.Token = testToken
	cfg.APIBase = api.srv.URL
	if cfg.Lookup == nil {
		cfg.Lookup = func(string) ([]byte, bool, error) { return []byte(videoInfo), false, nil }
	}
	b := New(cfg)
	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan struct{})
	go func() { b.Run(ctx); close(done) }()
	t.Cleanup(func() { cancel(); <-done })
	return b
}

func TestLinkGetsTheWebsitesOptions(t *testing.T) {
	api := newFakeAPI(t)
	var looked string
	startBot(t, api, Config{Lookup: func(u string) ([]byte, bool, error) {
		looked = u
		return []byte(videoInfo), false, nil
	}})

	api.push(privateText(42, "look https://youtu.be/aqz-KE-bpKQ please"))

	got := api.said("Big Buck Bunny")
	if looked != "https://youtu.be/aqz-KE-bpKQ" {
		t.Fatalf("looked up %q", looked)
	}
	kb := got.params["reply_markup"]
	for _, want := range []string{"1080p MP4 48 MB", "Audio only (M4A 129k) 4 MB"} {
		if !strings.Contains(kb, want) {
			t.Errorf("keyboard %s lacks %q", kb, want)
		}
	}
}

func TestRefusesWhatTheWebsiteRefuses(t *testing.T) {
	api := newFakeAPI(t)
	startBot(t, api, Config{Lookup: func(u string) ([]byte, bool, error) {
		t.Errorf("looked up %q", u)
		return nil, false, errors.New("unexpected")
	}})

	api.push(privateText(1, "https://reddit.com/r/videos/1"))
	api.said("We don't support Reddit downloads right now.")

	api.push(privateText(2, "hello"))
	api.said("This is not a valid URL. Please paste a video link.")

	api.push(privateText(3, "/start"))
	api.said("Send me a link")
}

func TestGroupsGetPointedToAPrivateChat(t *testing.T) {
	api := newFakeAPI(t)
	startBot(t, api, Config{Lookup: func(u string) ([]byte, bool, error) {
		t.Errorf("looked up %q in a group", u)
		return nil, false, errors.New("unexpected")
	}})
	updateID++
	api.push(fmt.Sprintf(`{"update_id":%d,"message":{"message_id":1,"chat":{"id":-5,"type":"supergroup"},"text":"/start@SaveItBot https://youtu.be/x"}}`, updateID))
	got := api.said("private chat")
	if got.params["chat_id"] != "-5" {
		t.Fatalf("replied to %s", got.params["chat_id"])
	}
}

// fakeDownloads plays back a scripted list of job states, one per Poll.
type fakeDownloads struct {
	mu        sync.Mutex
	started   []string // "url format title"
	cancelled []string
	script    []Download
}

func (d *fakeDownloads) Start(url, format, title string) string {
	d.mu.Lock()
	defer d.mu.Unlock()
	d.started = append(d.started, url+" "+format+" "+title)
	return "0123456789abcdef01234567"
}

func (d *fakeDownloads) Poll(id string) (Download, bool) {
	d.mu.Lock()
	defer d.mu.Unlock()
	if len(d.script) == 0 {
		return Download{}, false
	}
	s := d.script[0]
	if len(d.script) > 1 {
		d.script = d.script[1:]
	}
	return s, true
}

func (d *fakeDownloads) Cancel(id string) {
	d.mu.Lock()
	defer d.mu.Unlock()
	d.cancelled = append(d.cancelled, id)
}

func running(pct float64) Download {
	return Download{Snapshot: jobs.Snapshot{Status: jobs.StatusRunning, Phase: "downloading", Progress: pct, Speed: 3.1 * 1024 * 1024, ETA: 6}}
}

func finished(t *testing.T, name string, body []byte) Download {
	path := filepath.Join(t.TempDir(), "job"+filepath.Ext(name))
	if err := os.WriteFile(path, body, 0o644); err != nil {
		t.Fatal(err)
	}
	return Download{Snapshot: jobs.Snapshot{Status: jobs.StatusDone, Progress: 100, Size: int64(len(body))}, Path: path, Name: name}
}

// buttonFor finds the callback data of the button whose text contains label.
func buttonFor(t *testing.T, c call, label string) string {
	t.Helper()
	var kb keyboard
	if err := json.Unmarshal([]byte(c.params["reply_markup"]), &kb); err != nil {
		t.Fatalf("reply_markup: %v", err)
	}
	for _, row := range kb.Rows {
		for _, b := range row {
			if strings.Contains(b.Text, label) {
				return b.Data
			}
		}
	}
	t.Fatalf("no %q button in %s", label, c.params["reply_markup"])
	return ""
}

func TestPickedFormatArrivesInTheChat(t *testing.T) {
	api := newFakeAPI(t)
	video := []byte("not really an mp4")
	dl := &fakeDownloads{script: []Download{running(42), finished(t, "Big Buck Bunny.mp4", video)}}
	startBot(t, api, Config{Downloads: dl, PollEvery: 10 * time.Millisecond})

	api.push(privateText(42, "https://youtu.be/aqz-KE-bpKQ"))
	api.push(tap(42, buttonFor(t, api.said("Big Buck Bunny"), "1080p")))

	api.said("Downloading 42% · 3.1 MB/s · 6s left")
	sent := api.waitFor("sendVideo", func(c call) bool { return c.method == "sendVideo" })
	if string(sent.file) != string(video) || sent.params["chat_id"] != "42" || sent.params["video"] != "Big Buck Bunny.mp4" {
		t.Fatalf("sendVideo got chat=%s name=%s file=%q", sent.params["chat_id"], sent.params["video"], sent.file)
	}
	if want := "https://youtu.be/aqz-KE-bpKQ 137+140 Big Buck Bunny"; len(dl.started) != 1 || dl.started[0] != want {
		t.Fatalf("started %q, want %q", dl.started, want)
	}
	api.said("Sent.")
}

func TestOldButtonsExpireWithTheDownloadTTL(t *testing.T) {
	api := newFakeAPI(t)
	dl := &fakeDownloads{}
	startBot(t, api, Config{Downloads: dl, TTL: 50 * time.Millisecond})

	api.push(privateText(42, "https://youtu.be/aqz-KE-bpKQ"))
	data := buttonFor(t, api.said("Big Buck Bunny"), "1080p")
	time.Sleep(60 * time.Millisecond)
	api.push(tap(42, data))
	api.said("This button has expired. Send the link again.")

	api.push(tap(42, "d:ffffffff:0")) // from before a restart
	api.push(tap(42, "garbage"))
	waitUntil(t, func() bool { return api.count("editMessageText") >= 3 })
	if len(dl.started) != 0 {
		t.Fatalf("expired buttons started %q", dl.started)
	}
}

func waitUntil(t *testing.T, ok func() bool) {
	t.Helper()
	for deadline := time.Now().Add(3 * time.Second); time.Now().Before(deadline); time.Sleep(5 * time.Millisecond) {
		if ok() {
			return
		}
	}
	t.Fatal("condition not met in time")
}

func TestOneDownloadPerChatUntilCancelled(t *testing.T) {
	api := newFakeAPI(t)
	dl := &fakeDownloads{script: []Download{running(10)}}
	startBot(t, api, Config{Downloads: dl, PollEvery: 10 * time.Millisecond})

	api.push(privateText(42, "https://youtu.be/aqz-KE-bpKQ"))
	api.push(tap(42, buttonFor(t, api.said("Big Buck Bunny"), "1080p")))
	progress := api.said("Downloading 10%")

	api.push(privateText(42, "https://youtu.be/jNQXAC9IVRw"))
	api.said("Still working on your last one.")
	api.push(privateText(7, "https://youtu.be/jNQXAC9IVRw")) // other chats are unaffected
	api.waitFor("lookup for chat 7", func(c call) bool { return c.params["chat_id"] == "7" && c.method == "editMessageText" })

	api.push(tap(42, buttonFor(t, progress, "Cancel")))
	api.said("Cancelled.")
	if len(dl.cancelled) != 1 || dl.cancelled[0] != "0123456789abcdef01234567" {
		t.Fatalf("cancelled %q", dl.cancelled)
	}

	api.push(privateText(42, "https://youtu.be/jNQXAC9IVRw"))
	waitUntil(t, func() bool { return api.count("sendMessage") >= 4 }) // looked up again, not refused
}

func bigFile(t *testing.T) Download {
	d := finished(t, "Big Buck Bunny.mp4", []byte("x"))
	d.Size = 60_000_000 // the size the job reports; the bytes on disk don't matter here
	return d
}

func TestFilesOverFiftyMBGetALinkInstead(t *testing.T) {
	api := newFakeAPI(t)
	startBot(t, api, Config{
		Downloads:     &fakeDownloads{script: []Download{bigFile(t)}},
		PollEvery:     10 * time.Millisecond,
		PublicBaseURL: "https://saveit.example/",
	})
	api.push(privateText(42, "https://youtu.be/aqz-KE-bpKQ"))
	api.push(tap(42, buttonFor(t, api.said("Big Buck Bunny"), "1080p")))

	got := api.said("https://saveit.example/download/file?id=0123456789abcdef01234567")
	if !strings.Contains(got.params["text"], "Too big for Telegram (57 MB)") || !strings.Contains(got.params["text"], "10 minutes") {
		t.Fatalf("link message: %q", got.params["text"])
	}
	if n := api.count("sendVideo") + api.count("sendDocument"); n != 0 {
		t.Fatalf("uploaded %d files over the limit", n)
	}
}

func TestFilesOverFiftyMBWithoutAPublicURL(t *testing.T) {
	api := newFakeAPI(t)
	startBot(t, api, Config{Downloads: &fakeDownloads{script: []Download{bigFile(t)}}, PollEvery: 10 * time.Millisecond})
	api.push(privateText(42, "https://youtu.be/aqz-KE-bpKQ"))
	api.push(tap(42, buttonFor(t, api.said("Big Buck Bunny"), "1080p")))
	api.said("Too big for Telegram (57 MB). Download it on the SaveIt website instead.")
}

func TestFailedDownloadsSayWhyAndFreeTheChat(t *testing.T) {
	api := newFakeAPI(t)
	failed := Download{Snapshot: jobs.Snapshot{Status: jobs.StatusFailed, Error: "This video is private."}}
	startBot(t, api, Config{Downloads: &fakeDownloads{script: []Download{failed}}, PollEvery: 10 * time.Millisecond})
	api.push(privateText(42, "https://youtu.be/aqz-KE-bpKQ"))
	api.push(tap(42, buttonFor(t, api.said("Big Buck Bunny"), "1080p")))
	api.said("This video is private.")

	api.push(privateText(42, "https://youtu.be/jNQXAC9IVRw"))
	waitUntil(t, func() bool { return api.count("sendMessage") >= 2 })
}

func TestVanishedJobsAskForTheLinkAgain(t *testing.T) {
	api := newFakeAPI(t)
	startBot(t, api, Config{Downloads: &fakeDownloads{}, PollEvery: 10 * time.Millisecond})
	api.push(privateText(42, "https://youtu.be/aqz-KE-bpKQ"))
	api.push(tap(42, buttonFor(t, api.said("Big Buck Bunny"), "1080p")))
	api.said("This download has expired. Send the link again.")
}

func TestProgressNamesEachPhase(t *testing.T) {
	api := newFakeAPI(t)
	queued := Download{Snapshot: jobs.Snapshot{Status: jobs.StatusQueued}}
	merging := Download{Snapshot: jobs.Snapshot{Status: jobs.StatusRunning, Phase: "merging", Progress: 100}}
	startBot(t, api, Config{
		Downloads: &fakeDownloads{script: []Download{queued, running(0), merging, finished(t, "a.m4a", []byte("aac"))}},
		PollEvery: 10 * time.Millisecond,
	})
	api.push(privateText(42, "https://youtu.be/aqz-KE-bpKQ"))
	api.push(tap(42, buttonFor(t, api.said("Big Buck Bunny"), "Audio only")))

	api.said("Waiting for a free download slot...")
	api.said("Downloading 0% · 3.1 MB/s · 6s left")
	api.said("Finishing up...")
	api.waitFor("sendAudio", func(c call) bool { return c.method == "sendAudio" && string(c.file) == "aac" })
}

func TestPollingConfirmsHandledUpdates(t *testing.T) {
	api := newFakeAPI(t)
	startBot(t, api, Config{})
	api.push(privateText(42, "hello"))
	id := updateID
	api.waitFor("getUpdates past the handled update", func(c call) bool {
		return c.method == "getUpdates" && c.params["offset"] == strconv.Itoa(id+1)
	})
}

func TestAnotherPollerIsLoggedOnceAndBackedOffFrom(t *testing.T) {
	var logs strings.Builder
	var logMu sync.Mutex
	log.SetOutput(writerFunc(func(p []byte) (int, error) {
		logMu.Lock()
		defer logMu.Unlock()
		return logs.Write(p)
	}))
	t.Cleanup(func() { log.SetOutput(os.Stderr) })

	api := newFakeAPI(t)
	api.status["getUpdates"] = http.StatusConflict
	startBot(t, api, Config{})
	time.Sleep(300 * time.Millisecond)

	if n := api.count("getUpdates"); n != 1 {
		t.Fatalf("getUpdates called %d times in 300ms, want 1 then a back-off", n)
	}
	logMu.Lock()
	defer logMu.Unlock()
	if n := strings.Count(logs.String(), "another instance"); n != 1 {
		t.Fatalf("logged the conflict %d times:\n%s", n, logs.String())
	}
}

func TestTransportErrorsNeverLeakBotToken(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(http.ResponseWriter, *http.Request) {}))
	srv.Close() // closed server forces a dial error from http.Client.Do

	client := &api{base: srv.URL, token: "999:SUPER_SECRET_TOKEN", http: &http.Client{}}
	err := client.call(context.Background(), "getUpdates", map[string]any{}, nil)
	if err == nil {
		t.Fatal("expected transport error, got nil")
	}
	if strings.Contains(err.Error(), "SUPER_SECRET_TOKEN") {
		t.Fatalf("error leaked bot token: %v", err)
	}
}

func TestRejectedUploadFallsBackToDownloadLink(t *testing.T) {
	api := newFakeAPI(t)
	api.status["sendVideo"] = http.StatusRequestEntityTooLarge
	startBot(t, api, Config{
		Downloads:     &fakeDownloads{script: []Download{finished(t, "clip.mp4", []byte("mp4"))}},
		PollEvery:     10 * time.Millisecond,
		PublicBaseURL: "https://saveit.example",
	})
	api.push(privateText(42, "https://youtu.be/aqz-KE-bpKQ"))
	api.push(tap(42, buttonFor(t, api.said("Big Buck Bunny"), "1080p")))

	got := api.said("Telegram didn't accept the file.")
	if !strings.Contains(got.params["text"], "https://saveit.example/download/file?id=0123456789abcdef01234567") {
		t.Fatalf("fallback message missing link: %q", got.params["text"])
	}
}

type writerFunc func([]byte) (int, error)

func (f writerFunc) Write(p []byte) (int, error) { return f(p) }
