package antbrowser

import (
	"bytes"
	"context"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/url"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"github.com/gorilla/websocket"
	"takealot/pkg/api"
)

type cdpTarget struct {
	ID                   string `json:"id"`
	Type                 string `json:"type"`
	Title                string `json:"title"`
	URL                  string `json:"url"`
	WebSocketDebuggerURL string `json:"webSocketDebuggerUrl"`
}

type cdpVersion struct {
	WebSocketDebuggerURL string `json:"webSocketDebuggerUrl"`
}

type cdpRPCRequest struct {
	ID     int64  `json:"id"`
	Method string `json:"method"`
	Params any    `json:"params,omitempty"`
}

type cdpRPCResponse struct {
	ID     int64           `json:"id"`
	Result json.RawMessage `json:"result,omitempty"`
	Error  *struct {
		Code    int    `json:"code"`
		Message string `json:"message"`
	} `json:"error,omitempty"`
}

var (
	cdpHTTPClient = &http.Client{
		Timeout: 10 * time.Second,
		Transport: &http.Transport{
			Proxy:                 nil,
			DialContext:           (&net.Dialer{Timeout: 3 * time.Second}).DialContext,
			ResponseHeaderTimeout: 8 * time.Second,
		},
	}
	cdpWSDialer = &websocket.Dialer{
		Proxy:            nil,
		HandshakeTimeout: 8 * time.Second,
	}
)

type cdpConn struct {
	ws     *websocket.Conn
	nextID atomic.Int64
	mu     sync.Mutex
}

func dialCDP(ctx context.Context, wsURL string) (*cdpConn, error) {
	u, err := url.Parse(strings.TrimSpace(wsURL))
	if err != nil || (u.Scheme != "ws" && u.Scheme != "wss") {
		return nil, errors.New("无效的 CDP WebSocket 地址")
	}
	host := u.Hostname()
	if !strings.EqualFold(host, "localhost") {
		ip := net.ParseIP(host)
		if ip == nil || !ip.IsLoopback() {
			return nil, errors.New("CDP 调试端口仅允许本机回环地址")
		}
	}
	conn, _, err := cdpWSDialer.DialContext(ctx, u.String(), nil)
	if err != nil {
		return nil, err
	}
	conn.SetReadLimit(16 * 1024 * 1024)
	return &cdpConn{ws: conn}, nil
}

func (c *cdpConn) Close() error {
	if c == nil || c.ws == nil {
		return nil
	}
	return c.ws.Close()
}

func (c *cdpConn) Call(ctx context.Context, method string, params any, out any) error {
	c.mu.Lock()
	defer c.mu.Unlock()

	if err := ctx.Err(); err != nil {
		return err
	}
	id := c.nextID.Add(1)
	done := make(chan struct{})
	go func() {
		select {
		case <-ctx.Done():
			_ = c.ws.Close()
		case <-done:
		}
	}()
	defer close(done)

	deadline, ok := ctx.Deadline()
	if !ok {
		deadline = time.Now().Add(30 * time.Second)
	}
	_ = c.ws.SetWriteDeadline(deadline)
	if err := c.ws.WriteJSON(cdpRPCRequest{ID: id, Method: method, Params: params}); err != nil {
		if ctx.Err() != nil {
			return ctx.Err()
		}
		return err
	}

	for {
		_ = c.ws.SetReadDeadline(deadline)
		_, raw, err := c.ws.ReadMessage()
		if err != nil {
			if ctx.Err() != nil {
				return ctx.Err()
			}
			return err
		}
		var resp cdpRPCResponse
		if err := json.Unmarshal(raw, &resp); err != nil {
			continue
		}
		if resp.ID != id {
			// Skip asynchronous CDP events.
			continue
		}
		if resp.Error != nil {
			return fmt.Errorf("CDP %s 失败 (%d): %s", method, resp.Error.Code, resp.Error.Message)
		}
		if out != nil && len(resp.Result) > 0 {
			if err := json.Unmarshal(resp.Result, out); err != nil {
				return err
			}
		}
		return nil
	}
}

func listCDPTargets(ctx context.Context, cdpBaseURL string) ([]cdpTarget, error) {
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, strings.TrimRight(cdpBaseURL, "/")+"/json/list", nil)
	if err != nil {
		return nil, err
	}
	resp, err := cdpHTTPClient.Do(req)
	if err != nil {
		return nil, err
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		return nil, fmt.Errorf("CDP /json/list 返回 HTTP %d", resp.StatusCode)
	}
	var targets []cdpTarget
	if err := json.NewDecoder(io.LimitReader(resp.Body, 4*1024*1024)).Decode(&targets); err != nil {
		return nil, err
	}
	return targets, nil
}

func getCDPBrowserWS(ctx context.Context, cdpBaseURL string) (string, error) {
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, strings.TrimRight(cdpBaseURL, "/")+"/json/version", nil)
	if err != nil {
		return "", err
	}
	resp, err := cdpHTTPClient.Do(req)
	if err != nil {
		return "", err
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		return "", fmt.Errorf("CDP /json/version 返回 HTTP %d", resp.StatusCode)
	}
	var version cdpVersion
	if err := json.NewDecoder(io.LimitReader(resp.Body, 1*1024*1024)).Decode(&version); err != nil {
		return "", err
	}
	if strings.TrimSpace(version.WebSocketDebuggerURL) == "" {
		return "", errors.New("CDP 未返回 browser WebSocket 地址")
	}
	return version.WebSocketDebuggerURL, nil
}

func targetMatchesOrigin(target cdpTarget, origin string) bool {
	if target.Type != "page" || strings.TrimSpace(target.WebSocketDebuggerURL) == "" {
		return false
	}
	u, err := url.Parse(strings.TrimSpace(target.URL))
	if err != nil || u.Scheme == "" || u.Host == "" {
		return false
	}
	return strings.EqualFold(u.Scheme+"://"+u.Host, origin)
}

func ensureOriginTarget(ctx context.Context, cdpBaseURL, origin, initialPath, existingTargetID string) (cdpTarget, error) {
	targets, err := listCDPTargets(ctx, cdpBaseURL)
	if err != nil {
		return cdpTarget{}, err
	}
	if existingTargetID != "" {
		for _, t := range targets {
			if t.ID == existingTargetID && targetMatchesOrigin(t, origin) {
				return t, nil
			}
		}
	}
	for _, t := range targets {
		if targetMatchesOrigin(t, origin) {
			return t, nil
		}
	}

	browserWS, err := getCDPBrowserWS(ctx, cdpBaseURL)
	if err != nil {
		return cdpTarget{}, err
	}
	bconn, err := dialCDP(ctx, browserWS)
	if err != nil {
		return cdpTarget{}, err
	}
	defer bconn.Close()

	var created struct {
		TargetID string `json:"targetId"`
	}
	if err := bconn.Call(ctx, "Target.createTarget", map[string]any{
		"url":        origin + initialPath,
		"background": true,
	}, &created); err != nil {
		return cdpTarget{}, err
	}
	if created.TargetID == "" {
		return cdpTarget{}, errors.New("指纹浏览器未返回新建标签页 ID")
	}

	waitDeadline := time.Now().Add(15 * time.Second)
	for {
		targets, err := listCDPTargets(ctx, cdpBaseURL)
		if err == nil {
			for _, t := range targets {
				if t.ID == created.TargetID && targetMatchesOrigin(t, origin) {
					return t, nil
				}
			}
		}
		if time.Now().After(waitDeadline) {
			// Even if still navigating/challenged, return the created target if it has a WS URL.
			for _, t := range targets {
				if t.ID == created.TargetID && strings.TrimSpace(t.WebSocketDebuggerURL) != "" {
					return t, nil
				}
			}
			return cdpTarget{}, fmt.Errorf("等待指纹浏览器加载 %s 超时", origin)
		}
		select {
		case <-ctx.Done():
			return cdpTarget{}, ctx.Err()
		case <-time.After(150 * time.Millisecond):
		}
	}
}

func navigateAndActivateTarget(ctx context.Context, cdpBaseURL, targetID, targetURL string) {
	navCtx, cancel := context.WithTimeout(ctx, 8*time.Second)
	defer cancel()
	if browserWS, err := getCDPBrowserWS(navCtx, cdpBaseURL); err == nil {
		if bconn, err := dialCDP(navCtx, browserWS); err == nil {
			_ = bconn.Call(navCtx, "Target.activateTarget", map[string]any{"targetId": targetID}, nil)
			_ = bconn.Close()
		}
	}
	targets, err := listCDPTargets(navCtx, cdpBaseURL)
	if err != nil {
		return
	}
	for _, t := range targets {
		if t.ID == targetID && strings.TrimSpace(t.WebSocketDebuggerURL) != "" {
			if pconn, err := dialCDP(navCtx, t.WebSocketDebuggerURL); err == nil {
				_ = pconn.Call(navCtx, "Page.navigate", map[string]any{"url": targetURL}, nil)
				_ = pconn.Close()
			}
			return
		}
	}
}

type cdpFetchPayload struct {
	Origin        string `json:"origin"`
	Path          string `json:"path"`
	Method        string `json:"method"`
	Body          string `json:"body"`
	Authorization string `json:"authorization"`
}

type cdpFetchResult struct {
	Status   int               `json:"status"`
	Headers  map[string]string `json:"headers"`
	Body     string            `json:"body"`
	IsBase64 bool              `json:"is_base64"`
	Error    string            `json:"error"`
}

// Isolated-world fetch executed inside the store's dedicated Ant Browser tab.
// Preserves Chromium TLS/HTTP2/User-Agent/cookies/proxy egress without ever
// exporting cookies to Go or exposing Authorization to page scripts.
const cdpFetchScript = `(async () => {
 const q = %s;
 if (location.origin !== q.origin) return JSON.stringify({error:'origin'});
 const controller = new AbortController();
 const timer = setTimeout(() => controller.abort(), 25000);
 try {
  const headers = {Accept: 'application/json, text/plain, */*'};
  if (q.authorization) headers.Authorization = q.authorization;
  if (q.body) headers['Content-Type'] = 'application/json';
  const response = await fetch(q.path, {
    method: q.method,
    headers,
    body: q.body || undefined,
    credentials: 'include',
    cache: 'no-store',
    redirect: 'error',
    signal: controller.signal
  });
  const contentType = response.headers.get('content-type') || '';
  const h = {'content-type': contentType, 'retry-after': response.headers.get('retry-after') || ''};
  const isText = contentType === '' || /json|text|xml|javascript|html|charset/i.test(contentType);
  if (isText) {
    const body = await response.text();
    const challenge = response.headers.get('cf-mitigated') === 'challenge' || (/^\s*</.test(body) && /Just a moment|cf-chl|challenge-platform/i.test(body));
    if (challenge) h['cf-mitigated'] = 'challenge';
    return JSON.stringify({status: response.status, headers: h, body, is_base64: false});
  }
  const buf = new Uint8Array(await response.arrayBuffer());
  let binary = '';
  const chunk = 0x8000;
  for (let i = 0; i < buf.length; i += chunk) {
    binary += String.fromCharCode.apply(null, Array.from(buf.subarray(i, i + chunk)));
  }
  return JSON.stringify({status: response.status, headers: h, body: btoa(binary), is_base64: true});
 } catch (e) {
  return JSON.stringify({error: e && e.name === 'AbortError' ? 'timeout' : 'network'});
 } finally {
  clearTimeout(timer);
 }
})()`

var errInstanceChanged = errors.New("店铺浏览器实例已变更，已取消请求")

func evalFetchInPage(ctx context.Context, pageWSURL string, req *http.Request, payload cdpFetchPayload, current func() bool) (*http.Response, error) {
	conn, err := dialCDP(ctx, pageWSURL)
	if err != nil {
		return nil, err
	}
	defer conn.Close()

	var frameTree struct {
		FrameTree struct {
			Frame struct {
				ID string `json:"id"`
			} `json:"frame"`
		} `json:"frameTree"`
	}
	if err := conn.Call(ctx, "Page.getFrameTree", nil, &frameTree); err != nil {
		return nil, err
	}
	frameID := frameTree.FrameTree.Frame.ID
	if frameID == "" {
		return nil, errors.New("指纹浏览器页面主框架不可用")
	}

	var world struct {
		ExecutionContextID int `json:"executionContextId"`
	}
	if err := conn.Call(ctx, "Page.createIsolatedWorld", map[string]any{
		"frameId":   frameID,
		"worldName": "takealot-api-transport",
	}, &world); err != nil {
		return nil, err
	}

	argsJSON, err := json.Marshal(payload)
	if err != nil {
		return nil, err
	}
	expression := fmt.Sprintf(cdpFetchScript, string(argsJSON))

	var evalResp struct {
		Result struct {
			Type  string `json:"type"`
			Value any    `json:"value"`
		} `json:"result"`
		ExceptionDetails *struct {
			Text string `json:"text"`
		} `json:"exceptionDetails"`
	}
	params := map[string]any{
		"expression":    expression,
		"awaitPromise":  true,
		"returnByValue": true,
	}
	if world.ExecutionContextID > 0 {
		params["contextId"] = world.ExecutionContextID
	}
	if err := api.CheckPriceGuard(ctx); err != nil {
		return nil, err
	}
	// The process can exit while a target is being opened. Validate again
	// on the connected page socket before sending any business request.
	if !current() {
		return nil, errInstanceChanged
	}
	if err := conn.Call(ctx, "Runtime.evaluate", params, &evalResp); err != nil {
		return nil, err
	}
	if evalResp.ExceptionDetails != nil {
		return nil, errors.New("指纹浏览器页面脚本执行异常")
	}
	rawStr, ok := evalResp.Result.Value.(string)
	if !ok || rawStr == "" {
		return nil, errors.New("指纹浏览器未返回有效响应")
	}

	var parsed cdpFetchResult
	if err := json.Unmarshal([]byte(rawStr), &parsed); err != nil {
		return nil, errors.New("指纹浏览器响应格式无效")
	}
	if parsed.Error != "" {
		return nil, fmt.Errorf("antbrowser_fetch:%s", parsed.Error)
	}
	if parsed.Status < 100 || parsed.Status > 599 {
		return nil, errors.New("指纹浏览器未返回有效 HTTP 状态码")
	}

	var bodyBytes []byte
	if parsed.IsBase64 {
		decoded, err := base64.StdEncoding.DecodeString(parsed.Body)
		if err != nil {
			return nil, errors.New("解码指纹浏览器二进制响应失败")
		}
		bodyBytes = decoded
	} else {
		bodyBytes = []byte(parsed.Body)
	}

	headers := make(http.Header)
	for k, v := range parsed.Headers {
		if v != "" {
			headers.Set(k, v)
		}
	}
	return &http.Response{
		StatusCode:    parsed.Status,
		Status:        fmt.Sprintf("%d %s", parsed.Status, http.StatusText(parsed.Status)),
		Header:        headers,
		Body:          io.NopCloser(bytes.NewReader(bodyBytes)),
		ContentLength: int64(len(bodyBytes)),
		Request:       req,
	}, nil
}
