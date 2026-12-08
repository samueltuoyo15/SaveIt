package handlers

import (
	"context"
	"io"
	"net/http"
	"time"
)

const (
	myhapprSupportersURL = "https://api.myhappr.com/api/v1/public/subpages/samueltuoyo/saveit/supporters?limit=20"
	supportersCacheKey   = "supporters:v1"
)

// Supporters proxies the public Myhappr supporters list with a 5 minute Redis
// cache to avoid browser CORS blocks and rate-limiting upstream.
func (h *Handler) Supporters(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodGet {
		writeError(w, http.StatusMethodNotAllowed, "method not allowed")
		return
	}

	if cached, ok := h.Cache.Get(supportersCacheKey); ok {
		w.Header().Set("Content-Type", "application/json")
		w.Header().Set("Cache-Control", "public, max-age=300")
		_, _ = w.Write(cached)
		return
	}

	ctx, cancel := context.WithTimeout(r.Context(), 5*time.Second)
	defer cancel()

	req, err := http.NewRequestWithContext(ctx, http.MethodGet, myhapprSupportersURL, nil)
	if err != nil {
		writeJSON(w, http.StatusOK, map[string]any{"data": map[string]any{"items": []any{}}})
		return
	}
	resp, err := http.DefaultClient.Do(req)
	if err != nil || resp.StatusCode != http.StatusOK {
		if resp != nil {
			resp.Body.Close()
		}
		writeJSON(w, http.StatusOK, map[string]any{"data": map[string]any{"items": []any{}}})
		return
	}
	defer resp.Body.Close()

	body, err := io.ReadAll(io.LimitReader(resp.Body, 256<<10))
	if err != nil || len(body) == 0 {
		writeJSON(w, http.StatusOK, map[string]any{"data": map[string]any{"items": []any{}}})
		return
	}

	h.Cache.Set(supportersCacheKey, body, 5*time.Minute)
	w.Header().Set("Content-Type", "application/json")
	w.Header().Set("Cache-Control", "public, max-age=300")
	_, _ = w.Write(body)
}
