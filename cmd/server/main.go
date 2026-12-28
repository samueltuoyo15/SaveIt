package main

import (
	"context"
	"log"
	"net/http"
	"os"
	"path/filepath"
	"runtime"
	"strconv"
	"strings"
	"time"

	"Saveit/internal/cache"
	"Saveit/internal/formats"
	"Saveit/internal/handlers"
	"Saveit/internal/jobs"
	"Saveit/internal/telegram"
	"Saveit/internal/ytdlp"
	"Saveit/utils"

	"github.com/joho/godotenv"
)

func main() {
	runtime.GOMAXPROCS(runtime.NumCPU())
	log.Printf("Saveit starting on %d CPU cores", runtime.NumCPU())

	if os.Getenv("RAILWAY_ENVIRONMENT") == "" && os.Getenv("DOCKER_ENV") == "" {
		_ = godotenv.Load()
	}

	redisURL := os.Getenv("REDIS_URL")
	if redisURL == "" {
		redisURL = "redis://localhost:6379"
	}

	redisCache, err := cache.New(redisURL)
	if err != nil {
		log.Fatalf("Redis connection failed: %v", err)
	}
	defer redisCache.Close()

	maxDownloads, maxInfo := concurrencyLimits()

	downloadTTL := time.Duration(envInt("DOWNLOAD_TTL_MIN", 10)) * time.Minute

	jobManager, err := jobs.NewManager(jobs.Config{
		Dir:           envStr("DOWNLOAD_DIR", filepath.Join(os.TempDir(), "saveit")),
		MaxConcurrent: maxDownloads,
		JobTimeout:    time.Duration(envInt("DOWNLOAD_TIMEOUT_MIN", 45)) * time.Minute,
		TTL:           downloadTTL,
		AbandonAfter:  2 * time.Minute,
		MaxDiskBytes:  int64(envInt("DOWNLOAD_MAX_DISK_MB", 512)) << 20,
		OnComplete: func(mediaURL, format string, size int64) {
			go redisCache.RecordDownload(utils.PlatformName(mediaURL), downloadKind(format), size)
		},
	})
	if err != nil {
		log.Fatalf("download dir setup failed: %v", err)
	}

	ytdlp.StartAutoUpdater(12 * time.Hour)
	ytdlp.InitCookies()
	ytdlp.StartPOTServer()

	h := handlers.New(redisCache, jobManager, maxInfo)

	if token := os.Getenv("TELEGRAM_BOT_TOKEN"); token != "" {
		bot := telegram.New(telegram.Config{
			Token:         token,
			PublicBaseURL: os.Getenv("PUBLIC_BASE_URL"),
			Lookup:        h.Lookup,
			Downloads:     telegram.Jobs(jobManager),
			DailyDeliveries: func(chatID int64) int64 {
				return redisCache.IncrDailyCount("saveit:tg:tip", chatID)
			},
			TTL: downloadTTL,
		})
		go bot.Run(context.Background())
	}
	mux := http.NewServeMux()

	mux.Handle("/static/", withCacheControl("public, max-age=604800", http.StripPrefix("/static/", http.FileServer(http.Dir("static")))))
	mux.Handle("/public/", withCacheControl("public, max-age=604800", http.StripPrefix("/public/", http.FileServer(http.Dir("public")))))
	mux.HandleFunc("/sitemap.xml", func(w http.ResponseWriter, r *http.Request) {
		http.ServeFile(w, r, "public/sitemap.xml")
	})
	mux.HandleFunc("/robots.txt", func(w http.ResponseWriter, r *http.Request) {
		http.ServeFile(w, r, "public/robots.txt")
	})
	mux.HandleFunc("/manifest.webmanifest", func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/manifest+json; charset=utf-8")
		http.ServeFile(w, r, "public/manifest.webmanifest")
	})
	mux.HandleFunc("/sw.js", func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/javascript; charset=utf-8")
		w.Header().Set("Cache-Control", "no-cache")
		http.ServeFile(w, r, "public/sw.js")
	})
	mux.HandleFunc("/", func(w http.ResponseWriter, r *http.Request) {
		// Only serve index.html if the path is exactly "/"
		if r.URL.Path != "/" {
			http.NotFound(w, r)
			return
		}
		http.ServeFile(w, r, "templates/index.html")
	})
	mux.HandleFunc("/health", func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		w.Header().Set("Cache-Control", "no-store")
		w.WriteHeader(http.StatusOK)
		_, _ = w.Write([]byte(`{"status":"ok"}`))
	})
	mux.HandleFunc("/api/info", h.VideoInfo)
	mux.HandleFunc("/api/preview", h.VideoPreview)
	mux.HandleFunc("/api/stats", h.Stats)
	mux.HandleFunc("/api/supporters", h.Supporters)
	mux.HandleFunc("/api/download", h.StartDownload)
	mux.HandleFunc("/api/download/status", h.DownloadStatus)
	mux.HandleFunc("/api/download/cancel", h.CancelDownload)
	mux.HandleFunc("/download/file", h.DownloadFile)

	port := os.Getenv("PORT")
	if port == "" {
		port = "5000"
	}

	srv := &http.Server{
		Addr:              ":" + port,
		Handler:           requestLogger(mux),
		ReadHeaderTimeout: 30 * time.Second,
		WriteTimeout:      0,
		IdleTimeout:       120 * time.Second,
	}

	log.Printf("Saveit listening on :%s (GOMAXPROCS=%s)", port, strconv.Itoa(runtime.GOMAXPROCS(0)))
	log.Fatal(srv.ListenAndServe())
}

func envStr(key, def string) string {
	if v := os.Getenv(key); v != "" {
		return v
	}
	return def
}

func envInt(key string, def int) int {
	if v, err := strconv.Atoi(os.Getenv(key)); err == nil && v > 0 {
		return v
	}
	return def
}

func downloadKind(format string) string {
	f := strings.ToLower(format)
	if strings.HasPrefix(f, "photo-") {
		return "photos"
	}
	if _, _, ok := formats.ParseSubtitleFormat(f); ok {
		return "captions"
	}
	if !strings.Contains(f, "+") && (strings.Contains(f, "audio") || f == "139" || f == "140" || f == "141" || f == "249" || f == "250" || f == "251") {
		return "audio"
	}
	return "video"
}

// Each yt-dlp process (plus the Deno helper it runs for YouTube) peaks around
// 180-200 MB. On Kubernetes hosts one out-of-memory kill takes down the whole
// container, so size the limits from the container's memory unless set by env.
const perProcessMB = 200

func localPOTEnabled() bool {
	if v := strings.ToLower(strings.TrimSpace(os.Getenv("YTDLP_POT_DISABLED"))); v == "true" || v == "1" || v == "yes" {
		return false
	}
	return strings.TrimSpace(os.Getenv("YTDLP_POT_URL")) == ""
}

func computeConcurrencyLimits(limitMB int64, potLocal bool) (downloads, info int, lowMemory bool) {
	if limitMB <= 0 {
		return 2, 2, false
	}
	baseMB := int64(80)
	if potLocal {
		// The background bgutil Deno PO-token server uses ~150-160 MB.
		baseMB += 160
	}
	budget := int((limitMB - baseMB) / perProcessMB)
	if budget < 2 {
		lowMemory = true
		budget = 2
	}
	if budget > 12 {
		budget = 12
	}
	info = budget / 3
	if info < 1 {
		info = 1
	}
	downloads = budget - info
	if downloads < 1 {
		downloads = 1
	}
	return downloads, info, lowMemory
}

func concurrencyLimits() (downloads, info int) {
	limitMB := memoryLimitMB()
	downloads, info, lowMemory := computeConcurrencyLimits(limitMB, localPOTEnabled())
	if lowMemory {
		log.Printf("WARNING: only %d MB of memory; YouTube lookups need ~%d MB each. Use at least 512 MB.", limitMB, perProcessMB)
	}
	downloads = envInt("MAX_CONCURRENT_DOWNLOADS", downloads)
	info = envInt("MAX_CONCURRENT_INFO", info)
	if limitMB > 0 {
		log.Printf("memory limit %d MB -> %d downloads + %d lookups at once", limitMB, downloads, info)
	} else {
		log.Printf("memory limit unknown -> %d downloads + %d lookups at once", downloads, info)
	}
	return downloads, info
}

// memoryLimitMB reads the container's cgroup memory limit (v2, then v1).
// Returns 0 when there is no limit or it can't be read.
func memoryLimitMB() int64 {
	for _, p := range []string{"/sys/fs/cgroup/memory.max", "/sys/fs/cgroup/memory/memory.limit_in_bytes"} {
		b, err := os.ReadFile(p)
		if err != nil {
			continue
		}
		v, err := strconv.ParseInt(strings.TrimSpace(string(b)), 10, 64)
		if err != nil || v <= 0 || v >= 1<<50 {
			return 0 // "max" or effectively unlimited
		}
		return v / (1 << 20)
	}
	return 0
}

func withCacheControl(header string, next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Cache-Control", header)
		next.ServeHTTP(w, r)
	})
}

type statusWriter struct {
	http.ResponseWriter
	status int
}

func (w *statusWriter) WriteHeader(status int) {
	w.status = status
	w.ResponseWriter.WriteHeader(status)
}

func requestLogger(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		start := time.Now()
		sw := &statusWriter{ResponseWriter: w, status: http.StatusOK}
		next.ServeHTTP(sw, r)

		if r.URL.Path == "/health" || r.URL.Path == "/api/preview" || strings.HasPrefix(r.URL.Path, "/static/") || strings.HasPrefix(r.URL.Path, "/public/") {
			return
		}

		ip := utils.ClientIP(r)
		duration := time.Since(start).Round(time.Millisecond)
		log.Printf("[http] %s %s status=%d took=%s ip=%s", r.Method, r.URL.Path, sw.status, duration, ip)
	})
}
