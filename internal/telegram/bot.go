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
	Token           string
	APIBase         string                                                   // defaults to https://api.telegram.org
	PublicBaseURL   string                                                   // where /download/file is reachable, for files over 50 MB
	Lookup          func(url string) (resp []byte, cacheHit bool, err error) // handlers.Handler.Lookup
	Downloads       Downloads
	DailyDeliveries func(chatID int64) int64 // increments and returns today's delivery count for a chat; nil uses in-memory fallback
	PollEvery       time.Duration            // how often progress is checked and edited; default 3s
	TTL             time.Duration            // how long buttons and finished files last; default 10m
	TipDelay        time.Duration            // wait before sending the support note after delivery; default 200s
}

type dailyCount struct {
	day   string
	count int64
}

type Bot struct {
	cfg Config
	api *api

	mu      sync.Mutex
	offers  map[string]*offer            // button key -> the lookup it belongs to
	busy    map[int64]context.CancelFunc // chats with a lookup or download running
	pending map[int64]pendingClip        // chats that owe us a clip time range
	daily   map[int64]dailyCount         // in-memory fallback for per-chat daily delivery counts
}

// offer is one lookup's buttons. callback_data is capped at 64 bytes, too
// small for a URL, so buttons carry "d:<key>:<index>" into this map instead.
type offer struct {
	chat      int64
	url       string
	title     string
	formats   []formats.Format
	subtitles []formats.Subtitle
	clip      jobs.Clip // zero for a full download
	expires   time.Time
}

// pendingClip is a chat that tapped "Clip a range". The next non-link message
// is read as a start-end range and stored on the offer behind msgID.
type pendingClip struct {
	key     string
	msgID   int64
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
	if cfg.TipDelay <= 0 {
		cfg.TipDelay = 200 * time.Second
	}
	cfg.PublicBaseURL = strings.TrimRight(cfg.PublicBaseURL, "/")
	return &Bot{
		cfg:     cfg,
		api:     &api{base: cfg.APIBase, token: cfg.Token, http: &http.Client{}},
		offers:  map[string]*offer{},
		busy:    map[int64]context.CancelFunc{},
		pending: map[int64]pendingClip{},
		daily:   map[int64]dailyCount{},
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
	helpText     = "Send me a link from YouTube, TikTok, Instagram, Twitter / X, Facebook and more, and I'll send the video, audio or photos back. Tap Clip a range to get just a section."
	groupText    = "I only work in a private chat. Open a chat with me and send the link there."
	stillWorking = "Still working on your last one."
	clipAskText  = "Send the part you want as start-end, for example 0:10-1:15."
	clipExpired  = "That clip request expired. Send the link again."
)

// errClipRange is what a reply that is not a start-end range gets back.
var errClipRange = errors.New("Use a range like 0:10-1:15 or 1:02:05-1:03:00.")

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
		b.clearPending(m.Chat.ID)
		reply(helpText)
		return
	}
	if b.handlePendingReply(ctx, m, reply) {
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
	if err := json.Unmarshal(raw, &info); err != nil || (len(info.Formats) == 0 && len(info.Subtitles) == 0) {
		_ = b.api.edit(ctx, m.Chat.ID, msgID, "No downloadable formats were found for this link.", nil)
		return
	}
	key := newKey()
	o := &offer{
		chat:      m.Chat.ID,
		url:       link,
		title:     info.Title,
		formats:   info.Formats,
		subtitles: info.Subtitles,
		expires:   time.Now().Add(b.cfg.TTL),
	}
	b.mu.Lock()
	for k, old := range b.offers { // prune here so the map can't grow unbounded
		if time.Now().After(old.expires) {
			delete(b.offers, k)
		}
	}
	for id, p := range b.pending {
		if time.Now().After(p.expires) {
			delete(b.pending, id)
		}
	}
	b.offers[key] = o
	b.mu.Unlock()
	if len(o.formats) == 0 {
		_ = b.api.edit(ctx, m.Chat.ID, msgID, o.title+"\nSelect a caption track:", subtitlesKeyboard(key, o))
		return
	}
	_ = b.api.edit(ctx, m.Chat.ID, msgID, offerText(o), offerKeyboard(o, key))
}

func (b *Bot) onTap(ctx context.Context, q *callbackQuery) {
	chatID, msgID := q.Message.Chat.ID, q.Message.ID
	answer := func(toast string) {
		_ = b.api.call(ctx, "answerCallbackQuery", map[string]string{"callback_query_id": q.ID, "text": toast}, nil)
	}
	switch {
	case q.Data == "c":
		answer("")
		b.mu.Lock()
		if stop := b.busy[chatID]; stop != nil {
			stop()
		}
		_, hadPrompt := b.pending[chatID]
		delete(b.pending, chatID)
		b.mu.Unlock()
		if hadPrompt {
			_ = b.api.edit(ctx, chatID, msgID, "Cancelled.", nil)
		}
		return
	case strings.HasPrefix(q.Data, "k:"):
		b.onClipTap(ctx, chatID, msgID, strings.TrimPrefix(q.Data, "k:"), answer)
		return
	case strings.HasPrefix(q.Data, "n:"):
		b.onRemoveClip(ctx, chatID, msgID, strings.TrimPrefix(q.Data, "n:"), answer)
		return
	case strings.HasPrefix(q.Data, "s:") || strings.HasPrefix(q.Data, "b:"):
		answer("")
		showSubs := strings.HasPrefix(q.Data, "s:")
		key := q.Data[2:]
		o, ok := b.offerByKey(chatID, key)
		if !ok {
			_ = b.api.edit(ctx, chatID, msgID, "This button has expired. Send the link again.", nil)
			return
		}
		if showSubs {
			_ = b.api.edit(ctx, chatID, msgID, o.title+"\nSelect a caption track:", subtitlesKeyboard(key, o))
			return
		}
		_ = b.api.edit(ctx, chatID, msgID, offerText(o), offerKeyboard(o, key))
		return
	}

	o, formatID, label, clip, ok := b.offerFor(chatID, q.Data)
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
	b.clearPending(chatID)

	_ = b.api.edit(ctx, chatID, msgID, "Starting "+label+clipSuffix(clip)+"...", cancelButton)
	jobID := b.cfg.Downloads.Start(o.url, formatID, utils.SanitizeTitle(o.title), clip)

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
			b.deliver(ctx, chatID, msgID, jobID, o.title+clipSuffix(clip), d)
			return
		}
		if text := progressText(d.Snapshot, clip.GIF); text != shown {
			shown = text
			_ = b.api.edit(ctx, chatID, msgID, text, cancelButton)
		}
	}
}

// offerFor resolves "d:<key>:<index>" (media), "g:<key>" (GIF clip), or
// "sub:<key>:<index>" (captions) to a live offer in this chat. Buttons from
// before a restart, after the TTL, or from another chat resolve to nothing.
func (b *Bot) offerFor(chatID int64, data string) (*offer, string, string, jobs.Clip, bool) {
	if strings.HasPrefix(data, "g:") {
		o, ok := b.offerByKey(chatID, strings.TrimPrefix(data, "g:"))
		if !ok || !o.clip.Enabled() || o.clip.End-o.clip.Start > jobs.MaxGIFSeconds {
			return nil, "", "", jobs.Clip{}, false
		}
		f, ok := gifFormatFor(o.formats)
		if !ok {
			return nil, "", "", jobs.Clip{}, false
		}
		clip := o.clip
		clip.GIF = true
		return o, f.FormatID, "GIF", clip, true
	}
	parts := strings.Split(data, ":")
	if len(parts) != 3 {
		return nil, "", "", jobs.Clip{}, false
	}
	i, err := strconv.Atoi(parts[2])
	o, ok := b.offerByKey(chatID, parts[1])
	if err != nil || !ok || i < 0 {
		return nil, "", "", jobs.Clip{}, false
	}
	switch parts[0] {
	case "d":
		if i >= len(o.formats) {
			return nil, "", "", jobs.Clip{}, false
		}
		return o, o.formats[i].FormatID, o.formats[i].Label, o.clip, true
	case "sub":
		if i >= len(o.subtitles) {
			return nil, "", "", jobs.Clip{}, false
		}
		return o, o.subtitles[i].FormatID, subtitleLabel(o.subtitles[i]), jobs.Clip{}, true
	default:
		return nil, "", "", jobs.Clip{}, false
	}
}

// gifFormatFor picks the smallest video format at least 480p (since GIFs are
// scaled to 480px wide), falling back to the first video format.
func gifFormatFor(list []formats.Format) (formats.Format, bool) {
	var best formats.Format
	var first formats.Format
	foundFirst := false
	for _, f := range list {
		if f.HasPhoto || strings.HasPrefix(f.FormatID, "photo-") {
			continue
		}
		ext := strings.ToLower(f.Ext)
		if (f.HasAudio && !f.HasVideo) || (!f.HasVideo && (ext == "m4a" || ext == "mp3" || ext == "opus")) {
			continue
		}
		if !foundFirst {
			first = f
			foundFirst = true
		}
		if f.Height >= 480 && (best.FormatID == "" || f.Height < best.Height) {
			best = f
		}
	}
	if best.FormatID != "" {
		return best, true
	}
	return first, foundFirst
}

func subtitlesKeyboard(key string, o *offer) *keyboard {
	kb := &keyboard{}
	for i, sub := range o.subtitles {
		kb.Rows = append(kb.Rows, []button{{Text: subtitleLabel(sub), Data: fmt.Sprintf("sub:%s:%d", key, i)}})
	}
	if len(o.formats) > 0 {
		kb.Rows = append(kb.Rows, []button{{Text: "Back", Data: "b:" + key}})
	}
	return kb
}

func subtitleLabel(sub formats.Subtitle) string {
	if sub.Auto {
		return sub.Label + " (Auto · SRT)"
	}
	return sub.Label + " (SRT)"
}

// offerByKey returns a copy of a live offer in this chat, so callers can read
// its clip without holding the lock.
func (b *Bot) offerByKey(chatID int64, key string) (*offer, bool) {
	b.mu.Lock()
	o := b.offers[key]
	if o == nil || o.chat != chatID || time.Now().After(o.expires) {
		b.mu.Unlock()
		return nil, false
	}
	cp := *o
	b.mu.Unlock()
	return &cp, true
}

// onClipTap answers "Clip a range" by asking the chat for a time range. The
// chat stays free while we wait, so the next message is the reply.
func (b *Bot) onClipTap(ctx context.Context, chatID, msgID int64, key string, answer func(string)) {
	if _, ok := b.offerByKey(chatID, key); !ok {
		answer("")
		_ = b.api.edit(ctx, chatID, msgID, "This button has expired. Send the link again.", nil)
		return
	}
	b.mu.Lock()
	busy := b.busy[chatID] != nil
	if !busy {
		b.pending[chatID] = pendingClip{key: key, msgID: msgID, expires: time.Now().Add(b.cfg.TTL)}
	}
	b.mu.Unlock()
	if busy {
		answer(stillWorking)
		return
	}
	answer("")
	_ = b.api.edit(ctx, chatID, msgID, clipAskText, cancelButton)
}

// onRemoveClip clears a stored range and puts the full format picker back.
func (b *Bot) onRemoveClip(ctx context.Context, chatID, msgID int64, key string, answer func(string)) {
	var text string
	var kb *keyboard
	b.mu.Lock()
	if o := b.offers[key]; o != nil && o.chat == chatID && time.Now().Before(o.expires) {
		o.clip = jobs.Clip{}
		text, kb = offerText(o), offerKeyboard(o, key)
	}
	b.mu.Unlock()
	if text == "" {
		answer("")
		_ = b.api.edit(ctx, chatID, msgID, "This button has expired. Send the link again.", nil)
		return
	}
	answer("")
	_ = b.api.edit(ctx, chatID, msgID, text, kb)
}

// handlePendingReply reads a chat's reply to the clip prompt. It returns true
// when the message was consumed (a range, or a complaint about one), and false
// when it is a new link that should go through the normal lookup flow.
func (b *Bot) handlePendingReply(ctx context.Context, m *message, reply func(string)) bool {
	b.mu.Lock()
	p, waiting := b.pending[m.Chat.ID]
	expired := waiting && time.Now().After(p.expires)
	if expired {
		delete(b.pending, m.Chat.ID)
	}
	b.mu.Unlock()
	if !waiting {
		return false
	}
	if expired {
		if _, err := parseClipRange(m.Text); err == nil {
			reply(clipExpired)
			return true
		}
		return false
	}

	clip, err := parseClipRange(m.Text)
	if err != nil {
		if utils.ValidateURL(findLink(m.Text)) || strings.Contains(m.Text, "://") {
			b.clearPending(m.Chat.ID)
			return false
		}
		reply(err.Error())
		return true
	}
	b.applyClip(ctx, m.Chat.ID, p, clip)
	return true
}

// applyClip stores the range on the offer behind the prompt and shows the
// format picker again, now with the range in its heading.
func (b *Bot) applyClip(ctx context.Context, chatID int64, p pendingClip, clip jobs.Clip) {
	var text string
	var kb *keyboard
	b.mu.Lock()
	if o := b.offers[p.key]; o != nil && o.chat == chatID && time.Now().Before(o.expires) {
		o.clip = clip
		text, kb = offerText(o), offerKeyboard(o, p.key)
	}
	delete(b.pending, chatID)
	b.mu.Unlock()
	if text == "" {
		_ = b.api.edit(ctx, chatID, p.msgID, "This link has expired. Send it again.", nil)
		return
	}
	_ = b.api.edit(ctx, chatID, p.msgID, text, kb)
}

func (b *Bot) clearPending(chatID int64) {
	b.mu.Lock()
	delete(b.pending, chatID)
	b.mu.Unlock()
}

// offerText is the format picker heading, with the chosen range when set.
func offerText(o *offer) string {
	if !o.clip.Enabled() {
		return o.title
	}
	return fmt.Sprintf("%s\nClip %s-%s", o.title, clockText(o.clip.Start), clockText(o.clip.End))
}

// offerKeyboard lists the formats and the clip controls for one offer.
func offerKeyboard(o *offer, key string) *keyboard {
	kb := &keyboard{}
	for i, f := range o.formats {
		kb.Rows = append(kb.Rows, []button{{Text: f.Label, Data: fmt.Sprintf("d:%s:%d", key, i)}})
	}
	if canClip(o.formats) {
		if o.clip.Enabled() {
			if o.clip.End-o.clip.Start <= jobs.MaxGIFSeconds {
				if _, ok := gifFormatFor(o.formats); ok {
					kb.Rows = append(kb.Rows, []button{{Text: "Save as GIF", Data: "g:" + key}})
				}
			}
			kb.Rows = append(kb.Rows, []button{
				{Text: "Change clip", Data: "k:" + key},
				{Text: "Full video", Data: "n:" + key},
			})
		} else {
			kb.Rows = append(kb.Rows, []button{{Text: "Clip a range", Data: "k:" + key}})
		}
	}
	if len(o.subtitles) > 0 {
		kb.Rows = append(kb.Rows, []button{{Text: "Captions (SRT)", Data: "s:" + key}})
	}
	return kb
}

// canClip reports whether an offer has at least one non-photo format.
func canClip(list []formats.Format) bool {
	for _, f := range list {
		if !f.HasPhoto && !strings.HasPrefix(f.FormatID, "photo-") {
			return true
		}
	}
	return false
}

func clipSuffix(c jobs.Clip) string {
	if !c.Enabled() {
		return ""
	}
	return fmt.Sprintf(" (clip %s-%s)", clockText(c.Start), clockText(c.End))
}

// clockText formats seconds as 0:30 or 1:02:05 for messages.
func clockText(sec int) string {
	h, m, s := sec/3600, (sec%3600)/60, sec%60
	if h > 0 {
		return fmt.Sprintf("%d:%02d:%02d", h, m, s)
	}
	return fmt.Sprintf("%d:%02d", m, s)
}

// parseClipRange reads a start-end range such as "0:10-1:15" or "90-120".
// Each side accepts seconds, m:ss or h:mm:ss. Validation reuses jobs.Clip so
// the bot rejects exactly what the website rejects.
func parseClipRange(text string) (jobs.Clip, error) {
	parts := strings.Split(strings.TrimSpace(text), "-")
	if len(parts) != 2 {
		return jobs.Clip{}, errClipRange
	}
	start, ok1 := parseClock(parts[0])
	end, ok2 := parseClock(parts[1])
	if !ok1 || !ok2 {
		return jobs.Clip{}, errClipRange
	}
	clip := jobs.Clip{Start: start, End: end}
	if err := clip.Validate(); err != nil {
		return jobs.Clip{}, err
	}
	if !clip.Enabled() {
		return jobs.Clip{}, errClipRange
	}
	return clip, nil
}

func parseClock(s string) (int, bool) {
	s = strings.TrimSpace(s)
	if s == "" {
		return 0, false
	}
	parts := strings.Split(s, ":")
	if len(parts) > 3 {
		return 0, false
	}
	total := 0
	for i, p := range parts {
		if p == "" || len(p) > 5 {
			return 0, false
		}
		for _, r := range p {
			if r < '0' || r > '9' {
				return 0, false
			}
		}
		n, err := strconv.Atoi(p)
		if err != nil || (i > 0 && n > 59) {
			return 0, false
		}
		total = total*60 + n
	}
	return total, true
}

func (b *Bot) deliver(ctx context.Context, chatID, msgID int64, jobID, title string, d Download) {
	tooBigText := fmt.Sprintf("Too big for Telegram (%.0f MB).", float64(d.Size)/(1<<20))
	link := fmt.Sprintf("%s/download/file?id=%s", b.cfg.PublicBaseURL, jobID)
	linkText := fmt.Sprintf(" Download it here within %.0f minutes:\n%s", b.cfg.TTL.Minutes(), link)

	how := deliveryFor(d.Name, d.Size, b.cfg.PublicBaseURL)
	switch how {
	case sendLink:
		_ = b.api.edit(ctx, chatID, msgID, tooBigText+linkText, nil)
		b.scheduleTip(ctx, chatID)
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
	b.scheduleTip(ctx, chatID)
}

const tipText = "Enjoy your download!\n\nSaveIt is free and ad-free, kept running by one person. I'm trying to hit my ₦100,000 goal for the project before the year ends, and even the smallest amount helps keep the servers and proxies alive. No pressure at all.\n\nhttps://myhappr.com/samueltuoyo/saveit"

// scheduleTip sends a delayed support note after the 1st and 3rd completed
// deliveries for a chat each UTC day (at most 2 times per day, never back-to-back).
func (b *Bot) scheduleTip(ctx context.Context, chatID int64) {
	n := b.nextDailyDelivery(chatID)
	if n != 1 && n != 3 {
		return
	}
	delay := b.cfg.TipDelay
	go func() {
		t := time.NewTimer(delay)
		defer t.Stop()
		select {
		case <-ctx.Done():
			return
		case <-t.C:
		}
		if _, err := b.api.send(ctx, chatID, tipText, nil); err != nil && ctx.Err() == nil {
			log.Printf("[telegram] tip send failed chat=%d: %v", chatID, err)
		}
	}()
}

func (b *Bot) nextDailyDelivery(chatID int64) int64 {
	if b.cfg.DailyDeliveries != nil {
		if n := b.cfg.DailyDeliveries(chatID); n > 0 {
			return n
		}
	}
	today := time.Now().UTC().Format("2006-01-02")
	b.mu.Lock()
	defer b.mu.Unlock()
	for id, dc := range b.daily {
		if dc.day != today {
			delete(b.daily, id)
		}
	}
	dc := b.daily[chatID]
	if dc.day != today {
		dc = dailyCount{day: today}
	}
	dc.count++
	b.daily[chatID] = dc
	return dc.count
}

func progressText(s jobs.Snapshot, isGIF bool) string {
	switch {
	case s.Status == jobs.StatusQueued:
		return "Waiting for a free download slot..."
	case s.Phase == "converting":
		if isGIF {
			return "Converting clip to GIF..."
		}
		return "Converting audio..."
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
