package telegram

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"net/url"
	"time"
)

// api is a minimal Bot API client: JSON calls only, which is all the
// conversation needs. Uploads live in upload.go.
type api struct {
	base  string // https://api.telegram.org, or a fake in tests
	token string
	http  *http.Client
}

type apiError struct {
	Code int
	Desc string
}

func (e *apiError) Error() string { return fmt.Sprintf("telegram: %d %s", e.Code, e.Desc) }

func (a *api) url(method string) string { return a.base + "/bot" + a.token + "/" + method }

// callTimeout outlasts getUpdates' 50 second long poll, so a dead connection
// is noticed without cutting a healthy poll short.
const callTimeout = 75 * time.Second

func (a *api) call(ctx context.Context, method string, params, out any) error {
	ctx, cancel := context.WithTimeout(ctx, callTimeout)
	defer cancel()
	body, err := json.Marshal(params)
	if err != nil {
		return err
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, a.url(method), bytes.NewReader(body))
	if err != nil {
		return err
	}
	req.Header.Set("Content-Type", "application/json")
	return a.do(method, req, out)
}

func (a *api) do(method string, req *http.Request, out any) error {
	resp, err := a.http.Do(req)
	if err != nil {
		var ue *url.Error
		if errors.As(err, &ue) {
			// Strip the request URL so the bot token never reaches logs.
			return fmt.Errorf("telegram %s: %w", method, ue.Err)
		}
		return err
	}
	defer resp.Body.Close()
	var r struct {
		OK     bool            `json:"ok"`
		Result json.RawMessage `json:"result"`
		Code   int             `json:"error_code"`
		Desc   string          `json:"description"`
	}
	if err := json.NewDecoder(resp.Body).Decode(&r); err != nil {
		return fmt.Errorf("telegram: %s: %w", resp.Status, err)
	}
	if !r.OK {
		return &apiError{Code: r.Code, Desc: r.Desc}
	}
	if out != nil {
		return json.Unmarshal(r.Result, out)
	}
	return nil
}

type update struct {
	ID       int64          `json:"update_id"`
	Message  *message       `json:"message"`
	Callback *callbackQuery `json:"callback_query"`
}

type message struct {
	ID   int64  `json:"message_id"`
	Chat chat   `json:"chat"`
	Text string `json:"text"`
}

type chat struct {
	ID   int64  `json:"id"`
	Type string `json:"type"`
}

type callbackQuery struct {
	ID      string   `json:"id"`
	Data    string   `json:"data"`
	Message *message `json:"message"`
}

type button struct {
	Text string `json:"text"`
	Data string `json:"callback_data"`
}

type keyboard struct {
	Rows [][]button `json:"inline_keyboard"`
}

func (a *api) send(ctx context.Context, chatID int64, text string, kb *keyboard) (int64, error) {
	var m message
	params := map[string]any{
		"chat_id": chatID, "text": text,
		"link_preview_options": map[string]bool{"is_disabled": true},
	}
	if kb != nil {
		params["reply_markup"] = kb
	}
	err := a.call(ctx, "sendMessage", params, &m)
	return m.ID, err
}

// edit replaces a message's text and buttons. A nil keyboard removes them.
func (a *api) edit(ctx context.Context, chatID, msgID int64, text string, kb *keyboard) error {
	if kb == nil {
		kb = &keyboard{Rows: [][]button{}}
	}
	return a.call(ctx, "editMessageText", map[string]any{
		"chat_id": chatID, "message_id": msgID, "text": text, "reply_markup": kb,
		"link_preview_options": map[string]bool{"is_disabled": true},
	}, nil)
}
