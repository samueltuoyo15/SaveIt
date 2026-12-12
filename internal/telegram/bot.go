// Package telegram is an opt-in Telegram front end for SaveIt: send the bot a
// link, pick a format, get the file back in the chat. It drives the same info
// lookup and download jobs as the website (see docs/adr/0013-telegram-bot.md).
package telegram

import (
	"context"
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"log"
	"net/http"
	"os"
	"strconv"
	"strings"
	"sync"
	"time"

	"Saveit/internal/formats"
	"Saveit/internal/jobs"
	"Saveit/utils"
)

type Config struct {
	Token         string
	APIBase       string                                                   // defaults to https://api.telegram.org
	PublicBaseURL string                                                   // where /download/file is reachable, for files over 50 MB
	Lookup        func(url string) (resp []byte, cacheHit bool, err error) // handlers.Handler.Lookup
	Downloads     Downloads
	PollEvery     time.Duration // how often progress is checked and edited; default 3s
	TTL           time.Duration // how long buttons and finished files last; default 10m
}

type Bot struct {
	cfg Config
	api *api

	mu     sync.Mutex
	offers map[string]*offer            // button key -> the lookup it belongs to
	busy   map[int64]context.CancelFunc // chats with a lookup or download running
}

// offer is one lookup's buttons. callback_data is capped at 64 bytes, too
// small for a URL, so buttons carry "d:<key>:<index>" into this map instead.
type offer struct {
	chat    int64
	url     string
	title   string
	formats []formats.Format
	expires time.Time
}

func New(cfg Config) *Bot {
	if cfg.APIBase == "" {
		cfg.APIBase = "https://api.telegram.org"
	}
	if cfg.PollEvery <= 0 {
		cfg.PollEvery = 3 * time.Second
	}
	if cfg.TTL <= 0 {
		cfg.TTL = 10 * time.Minute
	}
	cfg.PublicBaseURL = strings.TrimRight(cfg.PublicBaseURL, "/")
	return &Bot{
		cfg:    cfg,
		api:    &api{base: cfg.APIBase, token: cfg.Token, http: &http.Client{}},
		offers: map[string]*offer{},
		busy:   map[int64]context.CancelFunc{},
	}
}

// Run long-polls for updates until ctx is cancelled. Each update is handled
// on its own goroutine; lookups and downloads are bounded by the shared
// infoSlots and job limits, and by one at a time per chat.
func (b *Bot) Run(ctx context.Context) {
	log.Printf("[telegram] bot polling for updates")
	var offset int64
	failing := false // log the first failure of a streak, not every retry
	for ctx.Err() == nil {
		var updates []update
		err := b.api.call(ctx, "getUpdates", map[string]any{
			"offset": offset, "timeout": 50,
			"allowed_updates": []string{"message", "callback_query"},
		}, &updates)
		if err != nil {
			if ctx.Err() != nil {
				return
			}
			wait := 5 * time.Second
			var apiErr *apiError
			if errors.As(err, &apiErr) && apiErr.Code == http.StatusConflict {
				// Only one process may poll a token. Leave the other one be.
				wait = 30 * time.Second
				err = fmt.Errorf("another instance is polling this bot token: %w", err)
			}
			if !failing {
				log.Printf("[telegram] getUpdates failed, retrying every %s: %v", wait, err)
				failing = true
			}
			select {
			case <-ctx.Done():
			case <-time.After(wait):
			}
			continue
		}
		if failing {
			log.Printf("[telegram] getUpdates recovered")
			failing = false
		}
		for _, u := range updates {
			offset = u.ID + 1
			go b.handle(ctx, u)
		}
	}
}

func (b *Bot) handle(ctx context.Context, u update) {
	switch {
	case u.Message != nil:
		b.onMessage(ctx, u.Message)
	case u.Callback != nil && u.Callback.Message != nil:
		b.onTap(ctx, u.Callback)
	}
}

const (
	helpText     = "Send me a link from YouTube, TikTok, Instagram, Twitter / X, Facebook and more, and I'll send the video, audio or photos back."
	groupText    = "I only work in a private chat. Open a chat with me and send the link there."
	stillWorking = "Still working on your last one."
)

var cancelButton = &keyboard{Rows: [][]button{{{Text: "Cancel", Data: "c"}}}}

// claim marks a chat busy for one lookup or download. The returned context
// is cancelled by the chat's Cancel button; done frees the chat.
func (b *Bot) claim(ctx context.Context, chatID int64) (context.Context, func(), bool) {
	b.mu.Lock()
	defer b.mu.Unlock()
	if _, busy := b.busy[chatID]; busy {
		return nil, nil, false
	}
	ctx, stop := context.WithCancel(ctx)
	b.busy[chatID] = stop
	return ctx, func() {
		stop()
		b.mu.Lock()
		delete(b.busy, chatID)
		b.mu.Unlock()
	}, true
}

func (b *Bot) onMessage(ctx context.Context, m *message) {
	reply := func(text string) {
		if _, err := b.api.send(ctx, m.Chat.ID, text, nil); err != nil {
			log.Printf("[telegram] send failed chat=%d: %v", m.Chat.ID, err)
		}
	}
	// Groups still deliver every message when the bot is an admin, so only
	// answer commands there, or the bot would reply to the whole conversation.
	if m.Chat.Type != "private" {
		if strings.HasPrefix(m.Text, "/") {
			reply(groupText)
		}
		return
	}
	if strings.HasPrefix(m.Text, "/") {
		reply(helpText)
		return
	}
	link := findLink(m.Text)
	if !utils.ValidateURL(link) {
		reply(utils.UnsupportedMessage(link))
		return
	}
	_, done, ok := b.claim(ctx, m.Chat.ID)
	if !ok {
		reply(stillWorking)
		return
	}
	defer done()
	msgID, err := b.api.send(ctx, m.Chat.ID, "Looking up your link...", nil)
	if err != nil {
		log.Printf("[telegram] send failed chat=%d: %v", m.Chat.ID, err)
		return
	}
	raw, _, err := b.cfg.Lookup(link)
	if err != nil {
		_ = b.api.edit(ctx, m.Chat.ID, msgID, err.Error(), nil)
		return
	}
	var info formats.VideoInfo
	if err := json.Unmarshal(raw, &info); err != nil || len(info.Formats) == 0 {
		_ = b.api.edit(ctx, m.Chat.ID, msgID, "No downloadable formats were found for this link.", nil)
		return
	}
	key := newKey()
	b.mu.Lock()
	for k, o := range b.offers { // prune here so the map can't grow unbounded
		if time.Now().After(o.expires) {
			delete(b.offers, k)
		}
	}
	b.offers[key] = &offer{chat: m.Chat.ID, url: link, title: info.Title, formats: info.Formats, expires: time.Now().Add(b.cfg.TTL)}
	b.mu.Unlock()
	kb := &keyboard{}
	for i, f := range info.Formats {
		kb.Rows = append(kb.Rows, []button{{Text: f.Label, Data: fmt.Sprintf("d:%s:%d", key, i)}})
	}
	_ = b.api.edit(ctx, m.Chat.ID, msgID, info.Title, kb)
}

func (b *Bot) onTap(ctx context.Context, q *callbackQuery) {
	chatID, msgID := q.Message.Chat.ID, q.Message.ID
	answer := func(toast string) {
		_ = b.api.call(ctx, "answerCallbackQuery", map[string]string{"callback_query_id": q.ID, "text": toast}, nil)
	}
	if q.Data == "c" {
		answer("")
		b.mu.Lock()
		if stop := b.busy[chatID]; stop != nil {
			stop()
		}
		b.mu.Unlock()
		return
	}

	o, f, ok := b.offerFor(chatID, q.Data)
	if !ok {
		answer("")
		_ = b.api.edit(ctx, chatID, msgID, "This button has expired. Send the link again.", nil)
		return
	}
	dlCtx, done, ok := b.claim(ctx, chatID)
	if !ok {
		answer(stillWorking)
		return
	}
	defer done()
	answer("")

	_ = b.api.edit(ctx, chatID, msgID, "Starting "+f.Label+"...", cancelButton)
	jobID := b.cfg.Downloads.Start(o.url, f.FormatID, utils.SanitizeTitle(o.title))

	t := time.NewTicker(b.cfg.PollEvery)
	defer t.Stop()
	shown := ""
	for {
		select {
		case <-dlCtx.Done():
			b.cfg.Downloads.Cancel(jobID)
			_ = b.api.edit(ctx, chatID, msgID, "Cancelled.", nil)
			return
		case <-t.C:
		}
		d, ok := b.cfg.Downloads.Poll(jobID)
		switch {
		case !ok:
			_ = b.api.edit(ctx, chatID, msgID, "This download has expired. Send the link again.", nil)
			return
		case d.Status == jobs.StatusFailed:
			_ = b.api.edit(ctx, chatID, msgID, d.Error, nil)
			return
		case d.Status == jobs.StatusDone:
			b.deliver(ctx, chatID, msgID, jobID, o.title, d)
			return
		}
		if text := progressText(d.Snapshot); text != shown {
			shown = text
			_ = b.api.edit(ctx, chatID, msgID, text, cancelButton)
		}
	}
}

// offerFor resolves "d:<key>:<index>" to a live offer in this chat. Buttons
// from before a restart, after the TTL, or from another chat resolve to nothing.
func (b *Bot) offerFor(chatID int64, data string) (*offer, formats.Format, bool) {
	parts := strings.Split(data, ":")
	if len(parts) != 3 || parts[0] != "d" {
		return nil, formats.Format{}, false
	}
	i, err := strconv.Atoi(parts[2])
	b.mu.Lock()
	o := b.offers[parts[1]]
	b.mu.Unlock()
	if err != nil || o == nil || o.chat != chatID || time.Now().After(o.expires) || i < 0 || i >= len(o.formats) {
		return nil, formats.Format{}, false
	}
	return o, o.formats[i], true
}

func (b *Bot) deliver(ctx context.Context, chatID, msgID int64, jobID, title string, d Download) {
	tooBigText := fmt.Sprintf("Too big for Telegram (%.0f MB).", float64(d.Size)/(1<<20))
	link := fmt.Sprintf("%s/download/file?id=%s", b.cfg.PublicBaseURL, jobID)
	linkText := fmt.Sprintf(" Download it here within %.0f minutes:\n%s", b.cfg.TTL.Minutes(), link)

	how := deliveryFor(d.Name, d.Size, b.cfg.PublicBaseURL)
	switch how {
	case sendLink:
		_ = b.api.edit(ctx, chatID, msgID, tooBigText+linkText, nil)
		return
	case tooBig:
		_ = b.api.edit(ctx, chatID, msgID, tooBigText+" Download it on the SaveIt website instead.", nil)
		return
	}

	// Open first: an open file keeps reading even if the janitor evicts it.
	f, err := os.Open(d.Path)
	if err != nil {
		_ = b.api.edit(ctx, chatID, msgID, "This download has expired. Send the link again.", nil)
		return
	}
	defer f.Close()
	_ = b.api.edit(ctx, chatID, msgID, "Sending to Telegram...", nil)
	if r := []rune(title); len(r) > 1024 { // Telegram's caption limit
		title = string(r[:1024])
	}
	fields := map[string]string{"caption": title}
	if how == sendVideo {
		fields["supports_streaming"] = "true"
	}
	if err := b.api.upload(ctx, how, chatID, f, d.Name, fields); err != nil {
		log.Printf("[telegram] upload failed chat=%d job=%s: %v", chatID, jobID, err)
		text := "Telegram didn't accept the file."
		if b.cfg.PublicBaseURL != "" {
			text += linkText
		}
		_ = b.api.edit(ctx, chatID, msgID, text, nil)
		return
	}
	_ = b.api.edit(ctx, chatID, msgID, "Sent.", nil)
}

func progressText(s jobs.Snapshot) string {
	switch {
	case s.Status == jobs.StatusQueued:
		return "Waiting for a free download slot..."
	case s.Phase == "merging": // also yt-dlp's fixups on audio-only files
		return "Finishing up..."
	}
	parts := []string{fmt.Sprintf("Downloading %.0f%%", s.Progress)}
	if s.Speed > 0 {
		parts = append(parts, fmt.Sprintf("%.1f MB/s", s.Speed/(1<<20)))
	}
	if s.ETA > 0 {
		parts = append(parts, (time.Duration(s.ETA)*time.Second).String()+" left")
	}
	return strings.Join(parts, " · ")
}

func newKey() string {
	k := make([]byte, 4)
	_, _ = rand.Read(k)
	return hex.EncodeToString(k)
}

// findLink returns the first http(s) URL in text, or the trimmed text itself
// so that utils.UnsupportedMessage can explain what is wrong with it.
func findLink(text string) string {
	for _, f := range strings.Fields(text) {
		if strings.HasPrefix(f, "https://") || strings.HasPrefix(f, "http://") {
			return f
		}
	}
	return strings.TrimSpace(text)
}
