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
	started   []string // "url format title" plus " clip=start-end" when clipped
	clips     []jobs.Clip
	cancelled []string
	script    []Download
}

func (d *fakeDownloads) Start(url, format, title string, clip jobs.Clip) string {
	d.mu.Lock()
	defer d.mu.Unlock()
	entry := url + " " + format + " " + title
	if clip.Enabled() {
		entry += fmt.Sprintf(" clip=%d-%d", clip.Start, clip.End)
	}
	d.started = append(d.started, entry)
	d.clips = append(d.clips, clip)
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
	converting := Download{Snapshot: jobs.Snapshot{Status: jobs.StatusRunning, Phase: "converting", Progress: 100}}
	merging := Download{Snapshot: jobs.Snapshot{Status: jobs.StatusRunning, Phase: "merging", Progress: 100}}
	startBot(t, api, Config{
		Downloads: &fakeDownloads{script: []Download{queued, running(0), converting, merging, finished(t, "a.m4a", []byte("aac"))}},
		PollEvery: 10 * time.Millisecond,
	})
	api.push(privateText(42, "https://youtu.be/aqz-KE-bpKQ"))
	api.push(tap(42, buttonFor(t, api.said("Big Buck Bunny"), "Audio only")))

	api.said("Waiting for a free download slot...")
	api.said("Downloading 0% · 3.1 MB/s · 6s left")
	api.said("Converting audio...")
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

const captionedVideoInfo = `{"title":"Big Buck Bunny","author":"Blender","formats":[
	{"format_id":"137+140","label":"1080p MP4 48 MB","ext":"mp4","filesize":50331648}],
	"subtitles":[
	{"lang":"en","label":"English","format_id":"subs-en"},
	{"lang":"fr","label":"French","format_id":"subs-auto-fr","auto":true}]}`

func TestCaptionsMenuBackAndDownload(t *testing.T) {
	api := newFakeAPI(t)
	srt := []byte("1\n00:00:01,000 --> 00:00:03,000\nHello\n")
	dl := &fakeDownloads{script: []Download{finished(t, "Big Buck Bunny.en.srt", srt)}}
	startBot(t, api, Config{
		Lookup:    func(string) ([]byte, bool, error) { return []byte(captionedVideoInfo), false, nil },
		Downloads: dl,
		PollEvery: 10 * time.Millisecond,
	})

	api.push(privateText(42, "https://youtu.be/aqz-KE-bpKQ"))
	offerMsg := api.said("Big Buck Bunny")
	api.push(tap(42, buttonFor(t, offerMsg, "Captions (SRT)")))
	subsMsg := api.said("Select a caption track:")

	api.push(tap(42, buttonFor(t, subsMsg, "Back")))
	waitUntil(t, func() bool { return api.count("editMessageText") >= 3 })
	backMsg := api.waitFor("restored format keyboard", func(c call) bool {
		return c.method == "editMessageText" && strings.Contains(c.params["reply_markup"], "1080p MP4 48 MB")
	})

	api.push(tap(42, buttonFor(t, backMsg, "Captions (SRT)")))
	waitUntil(t, func() bool { return api.count("editMessageText") >= 4 })
	subsMsg2 := api.waitFor("captions menu reopened", func(c call) bool {
		return c.method == "editMessageText" && strings.Contains(c.params["reply_markup"], "French (Auto · SRT)")
	})

	api.push(tap(42, buttonFor(t, subsMsg2, "English (SRT)")))
	sent := api.waitFor("sendDocument", func(c call) bool { return c.method == "sendDocument" })
	if string(sent.file) != string(srt) || sent.params["document"] != "Big Buck Bunny.en.srt" {
		t.Fatalf("sendDocument got name=%q file=%q", sent.params["document"], sent.file)
	}
	if want := "https://youtu.be/aqz-KE-bpKQ subs-en Big Buck Bunny"; len(dl.started) != 1 || dl.started[0] != want {
		t.Fatalf("started %q, want %q", dl.started, want)
	}
}

func TestOfferWithoutSubtitlesHidesCaptionsButton(t *testing.T) {
	api := newFakeAPI(t)
	startBot(t, api, Config{})

	api.push(privateText(42, "https://youtu.be/aqz-KE-bpKQ"))
	got := api.said("Big Buck Bunny")
	if strings.Contains(got.params["reply_markup"], "Captions (SRT)") {
		t.Fatalf("keyboard should not include Captions button: %s", got.params["reply_markup"])
	}
}

func TestExpiredCaptionButtonsAskForTheLinkAgain(t *testing.T) {
	api := newFakeAPI(t)
	startBot(t, api, Config{Downloads: &fakeDownloads{}})

	api.push(tap(42, "s:ffffffff"))
	api.push(tap(42, "b:ffffffff"))
	api.push(tap(42, "sub:ffffffff:0"))
	waitUntil(t, func() bool { return api.count("editMessageText") >= 3 })
	api.said("This button has expired. Send the link again.")
}

type writerFunc func([]byte) (int, error)

func (f writerFunc) Write(p []byte) (int, error) { return f(p) }

func TestParseClipRange(t *testing.T) {
	cases := []struct {
		in   string
		want jobs.Clip
		ok   bool
	}{
		{"0:10-1:15", jobs.Clip{Start: 10, End: 75}, true},
		{"90-120", jobs.Clip{Start: 90, End: 120}, true},
		{"1:02:05-1:03:00", jobs.Clip{Start: 3725, End: 3780}, true},
		{"0:10 - 1:15", jobs.Clip{Start: 10, End: 75}, true},
		{"0-0", jobs.Clip{}, false},
		{"1:15-0:10", jobs.Clip{}, false},
		{"soon", jobs.Clip{}, false},
		{"10:99-11:00", jobs.Clip{}, false},
		{"0:10", jobs.Clip{}, false},
		{"-5-10", jobs.Clip{}, false},
		{"0:00-25:00:00", jobs.Clip{}, false},
	}
	for _, tc := range cases {
		got, err := parseClipRange(tc.in)
		if (err == nil) != tc.ok || got != tc.want {
			t.Errorf("parseClipRange(%q) = (%+v, %v), want (%+v, ok=%v)", tc.in, got, err, tc.want, tc.ok)
		}
	}
}

func TestClipTextHelpers(t *testing.T) {
	for sec, want := range map[int]string{0: "0:00", 30: "0:30", 75: "1:15", 3725: "1:02:05"} {
		if got := clockText(sec); got != want {
			t.Errorf("clockText(%d) = %q, want %q", sec, got, want)
		}
	}
	if got := clipSuffix(jobs.Clip{}); got != "" {
		t.Errorf("empty clip suffix = %q", got)
	}
	if got := clipSuffix(jobs.Clip{Start: 10, End: 75}); got != " (clip 0:10-1:15)" {
		t.Errorf("clip suffix = %q", got)
	}
	o := &offer{title: "T"}
	if got := offerText(o); got != "T" {
		t.Errorf("plain offer text = %q", got)
	}
	o.clip = jobs.Clip{Start: 10, End: 75}
	if got := offerText(o); got != "T\nClip 0:10-1:15" {
		t.Errorf("clipped offer text = %q", got)
	}
}

// lastEdit returns the most recent editMessageText call.
func (f *fakeAPI) lastEdit() call {
	f.mu.Lock()
	defer f.mu.Unlock()
	for i := len(f.calls) - 1; i >= 0; i-- {
		if f.calls[i].method == "editMessageText" {
			return f.calls[i]
		}
	}
	return call{}
}

func TestClipRangeGoesIntoTheDownload(t *testing.T) {
	api := newFakeAPI(t)
	dl := &fakeDownloads{script: []Download{running(50), finished(t, "Big Buck Bunny (clip 10s-1m15s).mp4", []byte("mp4"))}}
	startBot(t, api, Config{Downloads: dl, PollEvery: 10 * time.Millisecond})

	api.push(privateText(42, "https://youtu.be/aqz-KE-bpKQ"))
	picker := api.said("Big Buck Bunny")
	api.push(tap(42, buttonFor(t, picker, "Clip a range")))
	api.said(clipAskText)

	api.push(privateText(42, "0:10-1:15"))
	clipped := api.said("Clip 0:10-1:15")
	if !strings.Contains(clipped.params["reply_markup"], "Full video") {
		t.Fatalf("clipped picker lacks remove control: %s", clipped.params["reply_markup"])
	}
	api.push(tap(42, buttonFor(t, clipped, "1080p")))

	api.said("Starting 1080p MP4 48 MB (clip 0:10-1:15)...")
	sent := api.waitFor("sendVideo", func(c call) bool { return c.method == "sendVideo" })
	if sent.params["caption"] != "Big Buck Bunny (clip 0:10-1:15)" {
		t.Errorf("caption = %q", sent.params["caption"])
	}
	if len(dl.clips) != 1 || dl.clips[0] != (jobs.Clip{Start: 10, End: 75}) {
		t.Fatalf("clip = %+v", dl.clips)
	}
	if want := "https://youtu.be/aqz-KE-bpKQ 137+140 Big Buck Bunny clip=10-75"; len(dl.started) != 1 || dl.started[0] != want {
		t.Fatalf("started %q, want %q", dl.started, want)
	}
}

func TestClipPromptKeepsAskingUntilTheRangeIsValid(t *testing.T) {
	api := newFakeAPI(t)
	dl := &fakeDownloads{script: []Download{finished(t, "Big Buck Bunny.mp4", []byte("mp4"))}}
	startBot(t, api, Config{Downloads: dl, PollEvery: 10 * time.Millisecond})

	api.push(privateText(42, "https://youtu.be/aqz-KE-bpKQ"))
	api.push(tap(42, buttonFor(t, api.said("Big Buck Bunny"), "Clip a range")))
	api.said(clipAskText)

	api.push(privateText(42, "soon"))
	api.said(errClipRange.Error())
	api.push(privateText(42, "1:15-0:10"))
	api.said("Clip end must be after the start.")

	// Still waiting, so a valid range lands on the offer and shows the picker.
	api.push(privateText(42, "90-120"))
	clipped := api.said("Clip 1:30-2:00")
	api.push(tap(42, buttonFor(t, clipped, "1080p")))
	api.waitFor("sendVideo", func(c call) bool { return c.method == "sendVideo" })
	if len(dl.clips) != 1 || dl.clips[0] != (jobs.Clip{Start: 90, End: 120}) {
		t.Fatalf("clip = %+v", dl.clips)
	}
}

func TestFullVideoButtonClearsTheClip(t *testing.T) {
	api := newFakeAPI(t)
	dl := &fakeDownloads{script: []Download{finished(t, "Big Buck Bunny.mp4", []byte("mp4"))}}
	startBot(t, api, Config{Downloads: dl, PollEvery: 10 * time.Millisecond})

	api.push(privateText(42, "https://youtu.be/aqz-KE-bpKQ"))
	api.push(tap(42, buttonFor(t, api.said("Big Buck Bunny"), "Clip a range")))
	api.said(clipAskText)
	api.push(privateText(42, "0:10-1:15"))
	clipped := api.said("Clip 0:10-1:15")

	before := api.count("editMessageText")
	api.push(tap(42, buttonFor(t, clipped, "Full video")))
	waitUntil(t, func() bool { return api.count("editMessageText") > before })
	plain := api.lastEdit()
	if plain.params["text"] != "Big Buck Bunny" {
		t.Errorf("picker text = %q, want plain title", plain.params["text"])
	}
	if strings.Contains(plain.params["reply_markup"], "Full video") || !strings.Contains(plain.params["reply_markup"], "Clip a range") {
		t.Errorf("keyboard after remove = %s", plain.params["reply_markup"])
	}

	api.push(tap(42, buttonFor(t, plain, "1080p")))
	api.waitFor("sendVideo", func(c call) bool { return c.method == "sendVideo" })
	if len(dl.clips) != 1 || dl.clips[0].Enabled() {
		t.Fatalf("clip after Full video = %+v", dl.clips)
	}
}

func TestNewLinkSupersedesClipPrompt(t *testing.T) {
	api := newFakeAPI(t)
	dl := &fakeDownloads{}
	var mu sync.Mutex
	var looked []string
	startBot(t, api, Config{
		Downloads: dl,
		Lookup: func(u string) ([]byte, bool, error) {
			mu.Lock()
			looked = append(looked, u)
			mu.Unlock()
			return []byte(videoInfo), false, nil
		},
	})
	api.push(privateText(42, "https://youtu.be/aqz-KE-bpKQ"))
	api.push(tap(42, buttonFor(t, api.said("Big Buck Bunny"), "Clip a range")))
	api.said(clipAskText)

	api.push(privateText(42, "https://youtu.be/other"))
	waitUntil(t, func() bool {
		mu.Lock()
		defer mu.Unlock()
		return len(looked) == 2
	})
	waitUntil(t, func() bool { return len(dl.started) == 0 })

	// The prompt is gone, so a bare range is just an invalid link now.
	api.push(privateText(42, "0:10-1:15"))
	api.said("This is not a valid URL")
}

func TestExpiredClipPromptAsksForTheLinkAgain(t *testing.T) {
	api := newFakeAPI(t)
	startBot(t, api, Config{Downloads: &fakeDownloads{}, TTL: 60 * time.Millisecond})

	api.push(privateText(42, "https://youtu.be/aqz-KE-bpKQ"))
	api.push(tap(42, buttonFor(t, api.said("Big Buck Bunny"), "Clip a range")))
	api.said(clipAskText)
	time.Sleep(80 * time.Millisecond)

	api.push(privateText(42, "0:10-1:15"))
	api.said(clipExpired)
}

func TestExpiredClipButtonAsksForTheLinkAgain(t *testing.T) {
	api := newFakeAPI(t)
	startBot(t, api, Config{Downloads: &fakeDownloads{}, TTL: 50 * time.Millisecond})

	api.push(privateText(42, "https://youtu.be/aqz-KE-bpKQ"))
	data := buttonFor(t, api.said("Big Buck Bunny"), "Clip a range")
	time.Sleep(60 * time.Millisecond)
	api.push(tap(42, data))
	api.said("This button has expired. Send the link again.")
}

func TestCancelClearsClipPrompt(t *testing.T) {
	api := newFakeAPI(t)
	startBot(t, api, Config{Downloads: &fakeDownloads{}})

	api.push(privateText(42, "https://youtu.be/aqz-KE-bpKQ"))
	api.push(tap(42, buttonFor(t, api.said("Big Buck Bunny"), "Clip a range")))
	prompt := api.said(clipAskText)
	api.push(tap(42, buttonFor(t, prompt, "Cancel")))
	api.said("Cancelled.")

	api.push(privateText(42, "0:10-1:15"))
	api.said("This is not a valid URL")
}

const multiHeightVideoInfo = `{"title":"Big Buck Bunny","author":"Blender","formats":[
	{"format_id":"401+140","label":"4K MP4","ext":"mp4","height":2160,"has_video":true,"has_audio":true},
	{"format_id":"135+140","label":"480p MP4","ext":"mp4","height":480,"has_video":true,"has_audio":true},
	{"format_id":"140","label":"Audio only (M4A)","ext":"m4a","has_audio":true}]}`

func TestShortClipShowsSaveAsGIFAndUploadsAnimation(t *testing.T) {
	api := newFakeAPI(t)
	converting := Download{Snapshot: jobs.Snapshot{Status: jobs.StatusRunning, Phase: "converting", Progress: 100}}
	gifBytes := []byte("GIF89a-test")
	dl := &fakeDownloads{script: []Download{converting, finished(t, "Big Buck Bunny (clip 5s-15s).gif", gifBytes)}}
	startBot(t, api, Config{
		Lookup:    func(string) ([]byte, bool, error) { return []byte(multiHeightVideoInfo), false, nil },
		Downloads: dl,
		PollEvery: 10 * time.Millisecond,
	})

	api.push(privateText(42, "https://youtu.be/aqz-KE-bpKQ"))
	api.push(tap(42, buttonFor(t, api.said("Big Buck Bunny"), "Clip a range")))
	api.said(clipAskText)

	api.push(privateText(42, "0:05-0:15"))
	clipped := api.said("Clip 0:05-0:15")
	api.push(tap(42, buttonFor(t, clipped, "Save as GIF")))

	api.said("Starting GIF (clip 0:05-0:15)...")
	api.said("Converting clip to GIF...")
	sent := api.waitFor("sendAnimation", func(c call) bool { return c.method == "sendAnimation" })
	if string(sent.file) != string(gifBytes) || sent.params["animation"] != "Big Buck Bunny (clip 5s-15s).gif" {
		t.Fatalf("sendAnimation got name=%q file=%q", sent.params["animation"], sent.file)
	}
	if len(dl.clips) != 1 || dl.clips[0] != (jobs.Clip{Start: 5, End: 15, GIF: true}) {
		t.Fatalf("clips = %+v", dl.clips)
	}
	if want := "https://youtu.be/aqz-KE-bpKQ 135+140 Big Buck Bunny clip=5-15"; len(dl.started) != 1 || dl.started[0] != want {
		t.Fatalf("started = %q, want compact 480p format %q", dl.started, want)
	}
}

func TestLongClipHidesSaveAsGIFButton(t *testing.T) {
	api := newFakeAPI(t)
	startBot(t, api, Config{Downloads: &fakeDownloads{}})

	api.push(privateText(42, "https://youtu.be/aqz-KE-bpKQ"))
	api.push(tap(42, buttonFor(t, api.said("Big Buck Bunny"), "Clip a range")))
	api.said(clipAskText)

	api.push(privateText(42, "0:10-0:30"))
	clipped := api.said("Clip 0:10-0:30")
	if strings.Contains(clipped.params["reply_markup"], "Save as GIF") {
		t.Fatalf("clips over %ds should not show Save as GIF: %s", jobs.MaxGIFSeconds, clipped.params["reply_markup"])
	}
}

func TestPhotoOfferHidesClipButton(t *testing.T) {
	const photoInfo = `{
		"title": "Sunset Photo",
		"formats": [
			{"format_id": "photo-1", "label": "Photo 1", "ext": "jpg", "has_photo": true}
		]
	}`
	api := newFakeAPI(t)
	startBot(t, api, Config{
		Lookup:    func(string) ([]byte, bool, error) { return []byte(photoInfo), false, nil },
		Downloads: &fakeDownloads{},
	})

	api.push(privateText(42, "https://www.instagram.com/p/abc123/"))
	offer := api.said("Sunset Photo")
	if strings.Contains(offer.params["reply_markup"], "Clip a range") {
		t.Fatalf("photo offer should not show Clip a range: %s", offer.params["reply_markup"])
	}
	if !strings.Contains(offer.params["reply_markup"], "Photo 1") {
		t.Fatalf("photo offer missing Photo 1 button: %s", offer.params["reply_markup"])
	}
}

func TestTipSentOnFirstAndThirdDownloadOnly(t *testing.T) {
	api := newFakeAPI(t)
	dl := &fakeDownloads{script: []Download{finished(t, "clip.mp4", []byte("mp4"))}}
	startBot(t, api, Config{
		Downloads: dl,
		PollEvery: 10 * time.Millisecond,
		TipDelay:  20 * time.Millisecond,
	})

	tipCount := func() int {
		api.mu.Lock()
		defer api.mu.Unlock()
		n := 0
		for _, c := range api.calls {
			if c.method == "sendMessage" && c.params["text"] == tipText {
				n++
			}
		}
		return n
	}

	deliverOnce := func(wantUploads int) {
		api.push(privateText(42, "https://youtu.be/aqz-KE-bpKQ"))
		waitUntil(t, func() bool {
			return api.lastEdit().params["text"] == "Big Buck Bunny"
		})
		btn := buttonFor(t, api.lastEdit(), "1080p")
		api.push(tap(42, btn))
		waitUntil(t, func() bool { return api.count("sendVideo") == wantUploads })
		waitUntil(t, func() bool { return api.lastEdit().params["text"] == "Sent." })
	}

	// 1st download -> sends tip after TipDelay
	deliverOnce(1)
	waitUntil(t, func() bool { return tipCount() == 1 })

	// 2nd download -> no tip
	deliverOnce(2)
	time.Sleep(60 * time.Millisecond)
	if got := tipCount(); got != 1 {
		t.Fatalf("after 2nd download, tipCount = %d, want 1", got)
	}

	// 3rd download -> sends tip (2nd and final tip for the day)
	deliverOnce(3)
	waitUntil(t, func() bool { return tipCount() == 2 })

	// 4th download -> no tip
	deliverOnce(4)
	time.Sleep(60 * time.Millisecond)
	if got := tipCount(); got != 2 {
		t.Fatalf("after 4th download, tipCount = %d, want 2", got)
	}
}
