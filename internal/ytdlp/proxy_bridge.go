package ytdlp

import (
	"bufio"
	"encoding/base64"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/url"
	"sync"
	"time"
)

// StartProxyBridge spins up a loopback-only HTTP proxy on 127.0.0.1:<ephemeral>
// that forwards connections to upstreamURL while preemptively injecting the
// upstream Proxy-Authorization header. FFmpeg's built-in httpproxy fails with
// HTTP 407 on authenticated HTTPS CONNECT tunnels (--download-sections clips),
// so giving yt-dlp and ffmpeg an unauthenticated loopback bridge prevents 407s
// and keeps proxy credentials out of child process argv and env vars.
func StartProxyBridge(upstreamURL string) (localURL string, closeFn func()) {
	noop := func() {}
	if upstreamURL == "" {
		return "", noop
	}
	u, err := url.Parse(upstreamURL)
	if err != nil || u.User == nil || u.Host == "" || (u.Scheme != "http" && u.Scheme != "https") {
		return upstreamURL, noop
	}
	user := u.User.Username()
	pass, hasPass := u.User.Password()
	if user == "" && !hasPass {
		return upstreamURL, noop
	}

	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		return upstreamURL, noop
	}

	hostPort := u.Host
	if u.Port() == "" {
		hostPort = net.JoinHostPort(u.Hostname(), "8080")
	}
	authHeader := "Basic " + base64.StdEncoding.EncodeToString([]byte(user+":"+pass))

	b := &proxyBridge{
		ln:         ln,
		upstream:   hostPort,
		authHeader: authHeader,
		conns:      make(map[net.Conn]struct{}),
	}
	go b.serve()
	return "http://" + ln.Addr().String(), b.close
}

type proxyBridge struct {
	ln         net.Listener
	upstream   string
	authHeader string

	mu     sync.Mutex
	closed bool
	conns  map[net.Conn]struct{}
}

func (b *proxyBridge) track(c net.Conn, add bool) bool {
	b.mu.Lock()
	defer b.mu.Unlock()
	if add {
		if b.closed {
			_ = c.Close()
			return false
		}
		b.conns[c] = struct{}{}
		return true
	}
	delete(b.conns, c)
	return true
}

func (b *proxyBridge) close() {
	b.mu.Lock()
	if b.closed {
		b.mu.Unlock()
		return
	}
	b.closed = true
	_ = b.ln.Close()
	conns := make([]net.Conn, 0, len(b.conns))
	for c := range b.conns {
		conns = append(conns, c)
	}
	b.conns = nil
	b.mu.Unlock()

	for _, c := range conns {
		_ = c.Close()
	}
}

func (b *proxyBridge) serve() {
	for {
		clientConn, err := b.ln.Accept()
		if err != nil {
			return
		}
		if !b.track(clientConn, true) {
			return
		}
		go b.handle(clientConn)
	}
}

func (b *proxyBridge) handle(clientConn net.Conn) {
	defer func() {
		b.track(clientConn, false)
		_ = clientConn.Close()
	}()

	_ = clientConn.SetReadDeadline(time.Now().Add(30 * time.Second))
	br := bufio.NewReader(clientConn)
	req, err := http.ReadRequest(br)
	if err != nil {
		return
	}
	_ = clientConn.SetReadDeadline(time.Time{})

	upConn, err := net.DialTimeout("tcp", b.upstream, 15*time.Second)
	if err != nil {
		_, _ = io.WriteString(clientConn, "HTTP/1.1 502 Bad Gateway\r\nConnection: close\r\n\r\n")
		return
	}
	if !b.track(upConn, true) {
		return
	}
	defer func() {
		b.track(upConn, false)
		_ = upConn.Close()
	}()

	if req.Method == http.MethodConnect {
		target := req.Host
		if target == "" {
			target = req.URL.Host
		}
		connectReq := fmt.Sprintf(
			"CONNECT %s HTTP/1.1\r\nHost: %s\r\nProxy-Authorization: %s\r\n\r\n",
			target, target, b.authHeader,
		)
		if _, err := io.WriteString(upConn, connectReq); err != nil {
			return
		}
		_ = upConn.SetReadDeadline(time.Now().Add(20 * time.Second))
		upBr := bufio.NewReader(upConn)
		resp, err := http.ReadResponse(upBr, req)
		if err != nil {
			return
		}
		_ = upConn.SetReadDeadline(time.Time{})
		if resp.StatusCode != http.StatusOK {
			_ = resp.Write(clientConn)
			return
		}
		_ = resp.Body.Close()
		if _, err := io.WriteString(clientConn, "HTTP/1.1 200 Connection established\r\n\r\n"); err != nil {
			return
		}
		pipeBidirectional(clientConn, br, upConn, upBr)
		return
	}

	req.Header.Set("Proxy-Authorization", b.authHeader)
	req.Header.Set("Connection", "close")
	req.Header.Del("Proxy-Connection")
	req.Close = true
	if err := req.WriteProxy(upConn); err != nil {
		return
	}
	_, _ = io.Copy(clientConn, upConn)
}

func pipeBidirectional(c1 net.Conn, r1 io.Reader, c2 net.Conn, r2 io.Reader) {
	var wg sync.WaitGroup
	wg.Add(2)
	copyHalf := func(dst net.Conn, src io.Reader) {
		defer wg.Done()
		_, _ = io.Copy(dst, src)
		if tcp, ok := dst.(*net.TCPConn); ok {
			_ = tcp.CloseWrite()
		}
	}
	go copyHalf(c2, r1)
	go copyHalf(c1, r2)
	wg.Wait()
}
