package telegram

import (
	"path/filepath"
	"strings"
)

// delivery is how a finished file reaches the chat. The upload kinds are
// named after the Bot API method that sends them.
type delivery string

const (
	sendVideo     delivery = "sendVideo"
	sendAnimation delivery = "sendAnimation"
	sendAudio     delivery = "sendAudio"
	sendPhoto     delivery = "sendPhoto"
	sendDocument  delivery = "sendDocument"
	sendLink      delivery = "link"    // too big to upload: link to /download/file
	tooBig        delivery = "too-big" // too big, and no public URL to link to
)

// The cloud Bot API caps uploads at 50 MB, and sendPhoto at 10 MB. Decimal
// megabytes keep us under the limit whichever way Telegram counts them.
const (
	maxUpload      = 50_000_000
	maxPhotoUpload = 10_000_000
)

func deliveryFor(name string, size int64, baseURL string) delivery {
	if size > maxUpload {
		if baseURL == "" {
			return tooBig
		}
		return sendLink
	}
	switch strings.ToLower(filepath.Ext(name)) {
	case ".mp4": // the only container Telegram plays inline
		return sendVideo
	case ".gif":
		return sendAnimation
	case ".m4a", ".mp3":
		return sendAudio
	case ".jpg", ".jpeg", ".png": // Telegram sendPhoto rejects .webp; fall through to sendDocument
		if size <= maxPhotoUpload {
			return sendPhoto
		}
	}
	return sendDocument
}

// field is the multipart field the Bot API method expects the file in.
func (d delivery) field() string {
	return strings.ToLower(strings.TrimPrefix(string(d), "send"))
}
