package telegram

import (
	"bytes"
	"context"
	"io"
	"mime/multipart"
	"net/http"
	"os"
	"strconv"
	"time"
)

// upload sends a file from disk with the given Bot API method. The body is
// streamed straight from the file with an exact Content-Length, so a 50 MB
// video is never held in memory.
func (a *api) upload(ctx context.Context, d delivery, chatID int64, f *os.File, name string, fields map[string]string) error {
	// 50 MB at a slow 100 KB/s takes about 8 minutes; past 10, give the chat back.
	ctx, cancel := context.WithTimeout(ctx, 10*time.Minute)
	defer cancel()
	st, err := f.Stat()
	if err != nil {
		return err
	}
	var buf bytes.Buffer
	mw := multipart.NewWriter(&buf)
	_ = mw.WriteField("chat_id", strconv.FormatInt(chatID, 10))
	for k, v := range fields {
		_ = mw.WriteField(k, v)
	}
	if _, err := mw.CreateFormFile(d.field(), name); err != nil {
		return err
	}
	headLen := buf.Len()
	_ = mw.Close() // appends the closing boundary after the head
	head, tail := buf.Bytes()[:headLen], buf.Bytes()[headLen:]

	body := io.MultiReader(bytes.NewReader(head), io.LimitReader(f, st.Size()), bytes.NewReader(tail))
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, a.url(string(d)), body)
	if err != nil {
		return err
	}
	req.ContentLength = int64(len(head)+len(tail)) + st.Size()
	req.Header.Set("Content-Type", mw.FormDataContentType())
	return a.do(string(d), req, nil)
}
