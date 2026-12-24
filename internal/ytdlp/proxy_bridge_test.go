package ytdlp

import (
	"bufio"
	"crypto/tls"
	"encoding/base64"
	"io"
	"net"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"sync/atomic"
	"testing"
)

// startStrictAuthProxy starts an HTTP CONNECT proxy that rejects requests
// lacking preemptive Proxy-Authorization with HTTP 407, matching Proxy-Cheap.
func startStrictAuthProxy(t *testing.T, wantUser, wantPass string) (addr string, connects *atomic.Int32) {
	t.Helper()
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = ln.Close() })

	wantAuth := "Basic " + base64.StdEncoding.EncodeToString([]byte(wantUser+":"+wantPass))
	var count atomic.Int32

	go func() {
		for {
			c, err := ln.Accept()
			if err != nil {
				return
			}
			go func(client net.Conn) {
				defer client.Close()
				br := bufio.NewReader(client)
				req, err := http.ReadRequest(br)
				if err != nil {
					return
				}
				if req.Header.Get("Proxy-Authorization") != wantAuth {
					_, _ = io.WriteString(client, "HTTP/1.1 407 Proxy Authentication Required\r\nProxy-Authenticate: Basic realm=\"proxy\"\r\nConnection: close\r\n\r\n")
					return
				}
				if req.Method != http.MethodConnect {
					_, _ = io.WriteString(client, "HTTP/1.1 405 Method Not Allowed\r\n\r\n")
					return
				}
				count.Add(1)
				up, err := net.Dial("tcp", req.Host)
				if err != nil {
					_, _ = io.WriteString(client, "HTTP/1.1 502 Bad Gateway\r\n\r\n")
					return
				}
				defer up.Close()
				_, _ = io.WriteString(client, "HTTP/1.1 200 Connection established\r\n\r\n")
				pipeBidirectional(client, br, up, up)
			}(c)
		}
	}()

	return ln.Addr().String(), &count
}

func TestProxyBridgeInjectsConnectAuthForHTTPSAndFFmpeg(t *testing.T) {
	proxyAddr, connects := startStrictAuthProxy(t, "pc_user", "pc_pass_session-12345678_ttl-10")
	upstreamURL := "http://pc_user:pc_pass_session-12345678_ttl-10@" + proxyAddr

	localProxy, closeBridge := StartProxyBridge(upstreamURL)
	defer closeBridge()

	if strings.Contains(localProxy, "pc_user") || strings.Contains(localProxy, "pc_pass") {
		t.Fatalf("local bridge URL leaked credentials: %q", localProxy)
	}

	dir := t.TempDir()
	sampleTxt := filepath.Join(dir, "hello.txt")
	if err := os.WriteFile(sampleTxt, []byte("ok-through-bridge"), 0o644); err != nil {
		t.Fatal(err)
	}

	tlsSrv := httptest.NewTLSServer(http.FileServer(http.Dir(dir)))
	defer tlsSrv.Close()

	pURL, err := url.Parse(localProxy)
	if err != nil {
		t.Fatal(err)
	}
	client := &http.Client{
		Transport: &http.Transport{
			Proxy:           http.ProxyURL(pURL),
			TLSClientConfig: &tls.Config{InsecureSkipVerify: true},
		},
	}
	resp, err := client.Get(tlsSrv.URL + "/hello.txt")
	if err != nil {
		t.Fatalf("HTTPS GET via bridge failed: %v", err)
	}
	body, _ := io.ReadAll(resp.Body)
	resp.Body.Close()
	if resp.StatusCode != http.StatusOK || string(body) != "ok-through-bridge" {
		t.Fatalf("unexpected response status=%d body=%q", resp.StatusCode, string(body))
	}

	if _, err := exec.LookPath("ffmpeg"); err != nil {
		t.Skip("ffmpeg not installed")
	}

	clipSrc := filepath.Join(dir, "clip.mp4")
	gen := exec.Command("ffmpeg", "-y", "-v", "error", "-f", "lavfi", "-i", "testsrc=duration=2:size=160x120:rate=10", "-pix_fmt", "yuv420p", clipSrc)
	if out, err := gen.CombinedOutput(); err != nil {
		t.Fatalf("generate mp4: %v (%s)", err, out)
	}

	clipOut := filepath.Join(dir, "out.mp4")
	ff := exec.Command("ffmpeg", "-y", "-v", "error", "-tls_verify", "0", "-ss", "0", "-t", "1", "-i", tlsSrv.URL+"/clip.mp4", "-c", "copy", clipOut)
	ff.Env = append(os.Environ(), "HTTP_PROXY="+localProxy, "http_proxy="+localProxy)
	if out, err := ff.CombinedOutput(); err != nil {
		t.Fatalf("ffmpeg over local proxy bridge failed: %v (%s)", err, out)
	}
	st, err := os.Stat(clipOut)
	if err != nil || st.Size() == 0 {
		t.Fatalf("ffmpeg produced empty clip: err=%v", err)
	}
	if connects.Load() < 2 {
		t.Fatalf("expected at least 2 proxied CONNECTs, got %d", connects.Load())
	}
}
