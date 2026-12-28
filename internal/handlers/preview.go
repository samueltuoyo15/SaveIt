package handlers

import (
	"context"
	"encoding/json"
	"io"
	"log"
	"net"
	"net/http"
	"net/url"
	"time"

	"Saveit/internal/formats"
	"Saveit/internal/ytdlp"
	"Saveit/utils"
)

const (
	previewCachePrefix = "preview:v1:"
	previewCacheTTL    = 15 * time.Minute
)

var directPreviewTransport = &http.Transport{
	Proxy:                 nil,
	DialContext:           (&net.Dialer{Timeout: 8 * time.Second, KeepAlive: 30 * time.Second}).DialContext,
	TLSHandshakeTimeout:   8 * time.Second,
	ResponseHeaderTimeout: 12 * time.Second,
	MaxIdleConns:          32,
	IdleConnTimeout:       60 * time.Second,
}

func (h *Handler) cachePreview(requestedURL, resolvedURL string, raw []byte) *formats.PreviewStream {
	ps := formats.PickPreviewStream(raw)
	if ps == nil || ps.URL == "" {
		return nil
	}
	b, err := json.Marshal(ps)
	if err != nil {
		return ps
	}
	if h.Cache != nil {
		h.Cache.Set(previewCachePrefix+requestedURL, b, previewCacheTTL)
		if resolvedURL != "" && resolvedURL != requestedURL {
			h.Cache.Set(previewCachePrefix+resolvedURL, b, previewCacheTTL)
		}
	}
	return ps
}

func (h *Handler) loadPreview(ctx context.Context, mediaURL string, forceRefresh bool) *formats.PreviewStream {
	if !forceRefresh && h.Cache != nil {
		if b, ok := h.Cache.Get(previewCachePrefix + mediaURL); ok {
			var ps formats.PreviewStream
			if json.Unmarshal(b, &ps) == nil && ps.URL != "" {
				return &ps
			}
		}
	}

	lookupCtx, cancel := context.WithTimeout(ctx, 30*time.Second)
	defer cancel()

	select {
	case h.infoSlots <- struct{}{}:
		defer func() { <-h.infoSlots }()
	case <-lookupCtx.Done():
		return nil
	}

	raw, err := ytdlp.FetchInfo(lookupCtx, mediaURL)
	if err != nil || len(raw) == 0 {
		return nil
	}
	return h.cachePreview(mediaURL, "", raw)
}

// VideoPreview streams a browser-playable progressive MP4/WebM with Range
// support so non-YouTube links can be previewed and scrubbed in the clip UI.
func (h *Handler) VideoPreview(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodGet && r.Method != http.MethodHead {
		http.Error(w, "method not allowed", http.StatusMethodNotAllowed)
		return
	}
	mediaURL := r.URL.Query().Get("url")
	if mediaURL == "" || !utils.ValidateURL(mediaURL) || ytdlp.IsYouTubeURL(mediaURL) {
		http.Error(w, "unsupported preview url", http.StatusBadRequest)
		return
	}

	ps := h.loadPreview(r.Context(), mediaURL, false)
	if ps == nil || !isPublicStreamURL(ps.URL) {
		http.Error(w, "preview unavailable", http.StatusNotFound)
		return
	}

	resp, err := openPreviewUpstream(r, ps)
	if err != nil || resp.StatusCode == http.StatusForbidden || resp.StatusCode == http.StatusGone {
		if resp != nil {
			resp.Body.Close()
		}
		if refreshed := h.loadPreview(r.Context(), mediaURL, true); refreshed != nil && isPublicStreamURL(refreshed.URL) {
			resp, err = openPreviewUpstream(r, refreshed)
			ps = refreshed
		}
	}
	if err != nil || resp == nil {
		log.Printf("[preview] upstream error url=%s: %v", mediaURL, err)
		http.Error(w, "preview stream failed", http.StatusBadGateway)
		return
	}
	defer resp.Body.Close()

	if resp.StatusCode != http.StatusOK && resp.StatusCode != http.StatusPartialContent {
		http.Error(w, "preview rejected by source", http.StatusBadGateway)
		return
	}

	ctype := resp.Header.Get("Content-Type")
	if ctype == "" || ctype == "application/octet-stream" || ctype == "binary/octet-stream" {
		if ps.Ext == "webm" {
			ctype = "video/webm"
		} else {
			ctype = "video/mp4"
		}
	}
	w.Header().Set("Content-Type", ctype)
	for _, hdr := range []string{"Content-Length", "Content-Range", "Accept-Ranges"} {
		if v := resp.Header.Get(hdr); v != "" {
			w.Header().Set(hdr, v)
		}
	}
	if w.Header().Get("Accept-Ranges") == "" {
		w.Header().Set("Accept-Ranges", "bytes")
	}
	w.Header().Set("X-Content-Type-Options", "nosniff")
	w.Header().Set("Cache-Control", "private, max-age=300")
	w.WriteHeader(resp.StatusCode)
	if r.Method != http.MethodHead {
		_, _ = io.Copy(w, resp.Body)
	}
}

func openPreviewUpstream(r *http.Request, ps *formats.PreviewStream) (*http.Response, error) {
	doReq := func(tr *http.Transport) (*http.Response, error) {
		req, err := http.NewRequestWithContext(r.Context(), r.Method, ps.URL, nil)
		if err != nil {
			return nil, err
		}
		for k, v := range ps.Headers {
			req.Header.Set(k, v)
		}
		if rng := r.Header.Get("Range"); rng != "" {
			req.Header.Set("Range", rng)
		}
		client := &http.Client{Transport: tr}
		return client.Do(req)
	}

	resp, err := doReq(directPreviewTransport)
	if err == nil && resp.StatusCode != http.StatusForbidden && resp.StatusCode != http.StatusUnauthorized {
		return resp, nil
	}
	proxyRaw := ytdlp.DownloadProxyURL()
	if proxyRaw == "" {
		proxyRaw = ytdlp.PrimaryProxyURL()
	}
	if proxyRaw == "" {
		return resp, err
	}
	pURL, pErr := url.Parse(proxyRaw)
	if pErr != nil {
		return resp, err
	}
	if resp != nil {
		resp.Body.Close()
	}
	proxiedTr := directPreviewTransport.Clone()
	proxiedTr.Proxy = http.ProxyURL(pURL)
	return doReq(proxiedTr)
}

func isPublicStreamURL(raw string) bool {
	u, err := url.Parse(raw)
	if err != nil || (u.Scheme != "http" && u.Scheme != "https") {
		return false
	}
	host := u.Hostname()
	if host == "" || host == "localhost" {
		return false
	}
	if ip := net.ParseIP(host); ip != nil {
		return !ip.IsLoopback() && !ip.IsPrivate() && !ip.IsLinkLocalUnicast()
	}
	return true
}
