package antbrowser

import (
	"bufio"
	"context"
	"crypto/tls"
	"encoding/base64"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/url"
	"strings"
	"sync"
	"time"

	"golang.org/x/net/proxy"
)

// proxyBridge exposes a local unauthenticated HTTP/CONNECT proxy on 127.0.0.1
// that forwards traffic through an authenticated upstream HTTP/HTTPS/SOCKS5
// proxy (since Chromium's --proxy-server flag does not support credentials).
type proxyBridge struct {
	upstream  *url.URL
	tlsConfig *tls.Config
	listener  net.Listener
	server    *http.Server
	closeMu   sync.Mutex
	closed    bool
}

func resolveChromiumProxy(rawProxy string) (proxyServerArg string, bridge *proxyBridge, err error) {
	trimmed := strings.TrimSpace(rawProxy)
	if trimmed == "" || strings.EqualFold(trimmed, DirectProxyURL) || trimmed == DirectProxyID {
		return "", nil, nil
	}
	u, err := url.Parse(trimmed)
	if err != nil || u.Hostname() == "" {
		return "", nil, fmt.Errorf("无效的代理地址: %s", rawProxy)
	}
	scheme := strings.ToLower(u.Scheme)
	switch scheme {
	case "http", "https", "socks5", "socks5h":
	default:
		return "", nil, fmt.Errorf("内置指纹内核暂仅支持 http/https/socks5 代理（当前不支持协议 %s）", scheme)
	}
	if u.User == nil {
		return trimmed, nil, nil
	}
	b, err := newProxyBridge(u)
	if err != nil {
		return "", nil, err
	}
	return "http://" + b.Addr(), b, nil
}

func newProxyBridge(upstream *url.URL) (*proxyBridge, error) {
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		return nil, fmt.Errorf("启动本地代理桥接失败: %w", err)
	}
	b := &proxyBridge{
		upstream: upstream,
		listener: ln,
	}
	b.server = &http.Server{
		Handler:           http.HandlerFunc(b.serveHTTP),
		ReadHeaderTimeout: 15 * time.Second,
	}
	go func() {
		_ = b.server.Serve(ln)
	}()
	return b, nil
}

func (b *proxyBridge) Addr() string {
	if b == nil || b.listener == nil {
		return ""
	}
	return b.listener.Addr().String()
}

func (b *proxyBridge) Close() error {
	if b == nil {
		return nil
	}
	b.closeMu.Lock()
	if b.closed {
		b.closeMu.Unlock()
		return nil
	}
	b.closed = true
	b.closeMu.Unlock()
	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
	defer cancel()
	_ = b.server.Shutdown(ctx)
	return b.listener.Close()
}

func (b *proxyBridge) serveHTTP(w http.ResponseWriter, r *http.Request) {
	if r.Method == http.MethodConnect {
		b.handleConnect(w, r)
		return
	}
	b.handlePlainHTTP(w, r)
}

func (b *proxyBridge) handleConnect(w http.ResponseWriter, r *http.Request) {
	upstreamConn, err := b.dialUpstreamTarget(r.Context(), r.Host)
	if err != nil {
		http.Error(w, err.Error(), http.StatusBadGateway)
		return
	}
	hijacker, ok := w.(http.Hijacker)
	if !ok {
		_ = upstreamConn.Close()
		http.Error(w, "hijacking unsupported", http.StatusInternalServerError)
		return
	}
	clientConn, _, err := hijacker.Hijack()
	if err != nil {
		_ = upstreamConn.Close()
		return
	}
	_, _ = clientConn.Write([]byte("HTTP/1.1 200 Connection Established\r\n\r\n"))

	var wg sync.WaitGroup
	wg.Add(2)
	go func() {
		defer wg.Done()
		_, _ = io.Copy(upstreamConn, clientConn)
		if tc, ok := upstreamConn.(interface{ CloseWrite() error }); ok {
			_ = tc.CloseWrite()
		}
	}()
	go func() {
		defer wg.Done()
		_, _ = io.Copy(clientConn, upstreamConn)
		if tc, ok := clientConn.(*net.TCPConn); ok {
			_ = tc.CloseWrite()
		}
	}()
	wg.Wait()
	_ = clientConn.Close()
	_ = upstreamConn.Close()
}

func (b *proxyBridge) handlePlainHTTP(w http.ResponseWriter, r *http.Request) {
	transport := &http.Transport{
		Proxy:                 http.ProxyURL(b.upstream),
		DialContext:           (&net.Dialer{Timeout: 15 * time.Second}).DialContext,
		ResponseHeaderTimeout: 30 * time.Second,
	}
	defer transport.CloseIdleConnections()

	outReq := r.Clone(r.Context())
	outReq.RequestURI = ""
	outReq.Header.Del("Proxy-Connection")
	outReq.Header.Del("Proxy-Authorization")

	resp, err := transport.RoundTrip(outReq)
	if err != nil {
		http.Error(w, err.Error(), http.StatusBadGateway)
		return
	}
	defer resp.Body.Close()

	for k, vals := range resp.Header {
		for _, v := range vals {
			w.Header().Add(k, v)
		}
	}
	w.WriteHeader(resp.StatusCode)
	_, _ = io.Copy(w, resp.Body)
}

func (b *proxyBridge) dialUpstreamTarget(ctx context.Context, targetAddr string) (net.Conn, error) {
	scheme := strings.ToLower(b.upstream.Scheme)
	switch scheme {
	case "socks5", "socks5h":
		var auth *proxy.Auth
		if b.upstream.User != nil {
			pass, _ := b.upstream.User.Password()
			auth = &proxy.Auth{
				User:     b.upstream.User.Username(),
				Password: pass,
			}
		}
		dialer, err := proxy.SOCKS5("tcp", upstreamAddress(b.upstream), auth, &net.Dialer{Timeout: 15 * time.Second})
		if err != nil {
			return nil, err
		}
		if ctxDialer, ok := dialer.(proxy.ContextDialer); ok {
			return ctxDialer.DialContext(ctx, "tcp", targetAddr)
		}
		return dialer.Dial("tcp", targetAddr)

	case "http", "https":
		dialer := &net.Dialer{Timeout: 15 * time.Second}
		addr := upstreamAddress(b.upstream)
		var conn net.Conn
		var err error
		if scheme == "https" {
			// tls.Dialer verifies the upstream hostname before sending CONNECT.
			td := &tls.Dialer{NetDialer: dialer, Config: b.tlsConfig}
			conn, err = td.DialContext(ctx, "tcp", addr)
		} else {
			conn, err = dialer.DialContext(ctx, "tcp", addr)
		}
		if err != nil {
			return nil, err
		}
		connectReq := &http.Request{
			Method: http.MethodConnect,
			URL:    &url.URL{Opaque: targetAddr},
			Host:   targetAddr,
			Header: make(http.Header),
		}
		if b.upstream.User != nil {
			pass, _ := b.upstream.User.Password()
			creds := base64.StdEncoding.EncodeToString([]byte(b.upstream.User.Username() + ":" + pass))
			connectReq.Header.Set("Proxy-Authorization", "Basic "+creds)
		}
		_ = conn.SetDeadline(time.Now().Add(15 * time.Second))
		if err := connectReq.Write(conn); err != nil {
			_ = conn.Close()
			return nil, err
		}
		resp, err := http.ReadResponse(bufio.NewReader(conn), connectReq)
		if err != nil {
			_ = conn.Close()
			return nil, err
		}
		_ = resp.Body.Close()
		_ = conn.SetDeadline(time.Time{})
		if resp.StatusCode != http.StatusOK {
			_ = conn.Close()
			return nil, fmt.Errorf("上游代理拒绝连接: HTTP %d", resp.StatusCode)
		}
		return conn, nil

	default:
		return nil, errors.New("不支持的代理协议")
	}
}

func upstreamAddress(u *url.URL) string {
	port := u.Port()
	if port == "" {
		switch u.Scheme {
		case "https":
			port = "443"
		case "http":
			port = "80"
		default:
			port = "1080"
		}
	}
	return net.JoinHostPort(u.Hostname(), port)
}
