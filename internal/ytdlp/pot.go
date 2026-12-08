package ytdlp

import (
	"log"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"time"
)

const defaultPOTDir = "/opt/bgutil"

// StartPOTServer runs the local bgutil PO token HTTP server (127.0.0.1:4416)
// in the background if it is installed in the container. yt-dlp's
// bgutil-ytdlp-pot-provider plugin discovers 127.0.0.1:4416 automatically.
// Disable with YTDLP_POT_DISABLED=true.
func StartPOTServer() {
	if v := strings.ToLower(strings.TrimSpace(os.Getenv("YTDLP_POT_DISABLED"))); v == "true" || v == "1" || v == "yes" {
		log.Printf("[pot] PO token server disabled")
		return
	}
	if strings.TrimSpace(os.Getenv("YTDLP_POT_URL")) != "" {
		log.Printf("[pot] using external PO token server: %s", os.Getenv("YTDLP_POT_URL"))
		return
	}

	dir := strings.TrimSpace(os.Getenv("YTDLP_POT_DIR"))
	if dir == "" {
		dir = defaultPOTDir
	}
	entry := filepath.Join(dir, "src", "main.ts")
	if _, err := os.Stat(entry); err != nil {
		return
	}

	go supervisePOT(dir, entry)
}

func supervisePOT(dir, entry string) {
	nodeModules := filepath.Join(dir, "node_modules")
	for {
		cmd := exec.Command(
			"deno", "run",
			"--allow-env",
			"--allow-net",
			"--allow-ffi="+nodeModules,
			"--allow-read="+nodeModules,
			entry,
			"--host", "127.0.0.1",
			"--port", "4416",
		)
		cmd.Dir = dir
		cmd.Stdout = os.Stdout
		cmd.Stderr = os.Stderr
		if err := cmd.Start(); err != nil {
			log.Printf("[pot] failed to start PO token server: %v", err)
			time.Sleep(10 * time.Second)
			continue
		}
		log.Printf("[pot] PO token server started on 127.0.0.1:4416 (pid %d)", cmd.Process.Pid)
		if err := cmd.Wait(); err != nil {
			log.Printf("[pot] PO token server exited (%v), restarting in 5s", err)
		}
		time.Sleep(5 * time.Second)
	}
}

func potArgs() []string {
	if u := strings.TrimSpace(os.Getenv("YTDLP_POT_URL")); u != "" {
		return []string{"--extractor-args", "youtubepot-bgutilhttp:base_url=" + u}
	}
	return nil
}
