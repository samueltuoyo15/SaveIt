package handlers

import (
	"crypto/subtle"
	"net/http"
	"os"
	"strings"
)

// Stats serves GET /api/stats protected by STATS_TOKEN (Bearer header or ?token=).
// Returns 404 when STATS_TOKEN is not configured so metrics stay private by default.
func (h *Handler) Stats(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodGet {
		writeError(w, http.StatusMethodNotAllowed, "method not allowed")
		return
	}

	expected := strings.TrimSpace(os.Getenv("STATS_TOKEN"))
	if expected == "" {
		http.NotFound(w, r)
		return
	}

	got := strings.TrimPrefix(r.Header.Get("Authorization"), "Bearer ")
	if got == r.Header.Get("Authorization") {
		got = r.URL.Query().Get("token")
	}
	if subtle.ConstantTimeCompare([]byte(got), []byte(expected)) != 1 {
		writeError(w, http.StatusUnauthorized, "unauthorized")
		return
	}

	stats, err := h.Cache.GetStats()
	if err != nil {
		writeError(w, http.StatusServiceUnavailable, "stats unavailable")
		return
	}
	w.Header().Set("Cache-Control", "no-store")
	writeJSON(w, http.StatusOK, stats)
}
