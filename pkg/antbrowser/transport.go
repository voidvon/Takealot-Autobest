package antbrowser

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"strings"
	"sync"
	"time"

	"takealot/pkg/api"
)

const (
	sellerOrigin      = "https://seller-api.takealot.com"
	publicOrigin      = "https://api.takealot.com"
	sellerInitialPath = "/v2/offers/count"
	publicInitialPath = "/rest/v-1-16-0/product-details/PLID98958583?platform=desktop"
)

var (
	takealotOrigins      = [2]string{sellerOrigin, publicOrigin}
	takealotInitialPaths = [2]string{sellerInitialPath, publicInitialPath}
)

type StoreLookupFunc func(storeID string) (StoreRef, error)
type VerificationCallback func(storeID string, required bool, message string)

type transportSession struct {
	sem chan struct{}

	mu                  sync.Mutex
	profileID           string
	proxyURL            string
	proxyNodeID         string
	debugPort           int
	cdpBaseURL          string
	targets             [2]string
	needsVerification   bool
	verificationMessage string
}

func newTransportSession() *transportSession {
	return &transportSession{sem: make(chan struct{}, 1)}
}

func (s *transportSession) acquire(ctx context.Context) error {
	select {
	case <-ctx.Done():
		return ctx.Err()
	case s.sem <- struct{}{}:
		return nil
	}
}

func (s *transportSession) release() { <-s.sem }

type StoreVerificationState struct {
	NeedsVerification bool
	Message           string
}

// Transport routes every store's Takealot API requests (repricing, buybox
// lookups, offer sync, price PATCH, orders/invoices) through that store's
// dedicated 1:1 Ant Browser instance over its loopback Chromium CDP port.
type Transport struct {
	mgr            *Manager
	storeLookup    StoreLookupFunc
	saveBinding    BindCallback
	onVerification VerificationCallback
	fallback       api.RequestTransport

	mu       sync.Mutex
	sessions map[string]*transportSession
}

func NewTransport(mgr *Manager, storeLookup StoreLookupFunc, saveBinding BindCallback, onVerification VerificationCallback, fallback api.RequestTransport) *Transport {
	return &Transport{
		mgr:            mgr,
		storeLookup:    storeLookup,
		saveBinding:    saveBinding,
		onVerification: onVerification,
		fallback:       fallback,
		sessions:       make(map[string]*transportSession),
	}
}

func (t *Transport) sessionFor(storeID string) *transportSession {
	t.mu.Lock()
	defer t.mu.Unlock()
	s, ok := t.sessions[storeID]
	if !ok {
		s = newTransportSession()
		t.sessions[storeID] = s
	}
	return s
}

func (t *Transport) ResetStore(storeID string) {
	t.mu.Lock()
	s, ok := t.sessions[storeID]
	t.mu.Unlock()
	if !ok {
		return
	}
	s.mu.Lock()
	s.debugPort = 0
	s.cdpBaseURL = ""
	s.targets = [2]string{}
	s.mu.Unlock()
}

func (t *Transport) VerificationStates() map[string]StoreVerificationState {
	t.mu.Lock()
	sessions := make(map[string]*transportSession, len(t.sessions))
	for id, s := range t.sessions {
		sessions[id] = s
	}
	t.mu.Unlock()

	out := make(map[string]StoreVerificationState, len(sessions))
	for id, s := range sessions {
		s.mu.Lock()
		if s.needsVerification {
			out[id] = StoreVerificationState{
				NeedsVerification: true,
				Message:           s.verificationMessage,
			}
		}
		s.mu.Unlock()
	}
	return out
}

func (t *Transport) notifyVerification(storeID string, required bool, message string) {
	if t.onVerification != nil {
		t.onVerification(storeID, required, message)
	}
}

func takealotOriginIndex(req *http.Request) (int, string, error) {
	if req == nil || req.URL == nil || req.URL.User != nil || req.URL.Fragment != "" {
		return -1, "", &api.VerificationRequiredError{Message: "指纹浏览器通道拒绝非法请求地址"}
	}
	origin := req.URL.Scheme + "://" + req.URL.Host
	for i, allowed := range takealotOrigins {
		if allowed == origin {
			return i, origin, nil
		}
	}
	return -1, "", &api.VerificationRequiredError{Message: "指纹浏览器通道拒绝非 Takealot API 地址"}
}

func (t *Transport) Do(storeID, proxy string, req *http.Request, direct func(*http.Request) (*http.Response, error)) (*http.Response, error) {
	if t == nil || t.mgr == nil || !t.mgr.Config().RouteAPITraffic {
		return t.doWithoutBrowserRouting(storeID, proxy, req, direct)
	}
	if err := req.Context().Err(); err != nil {
		return nil, err
	}
	originIdx, origin, err := takealotOriginIndex(req)
	if err != nil {
		return nil, err
	}
	if strings.TrimSpace(storeID) == "" || storeID == "all" {
		return nil, &api.VerificationRequiredError{Message: "缺少有效店铺标识，已阻止非隔离请求"}
	}

	// Read body once up front (writes are never retried; reads may recover a closed tab).
	var bodyBytes []byte
	if req.Body != nil {
		var readErr error
		bodyBytes, readErr = io.ReadAll(io.LimitReader(req.Body, 8*1024*1024+1))
		_ = req.Body.Close()
		if readErr != nil {
			return nil, readErr
		}
		if len(bodyBytes) > 8*1024*1024 {
			return nil, errors.New("请求正文超过浏览器会话限制")
		}
	}

	s := t.sessionFor(storeID)
	if err := s.acquire(req.Context()); err != nil {
		return nil, err
	}
	defer s.release()

	s.mu.Lock()
	if s.needsVerification {
		msg := firstNonEmpty(s.verificationMessage, "请在对应店铺的指纹浏览器窗口完成验证，随后点击“检查并恢复”")
		s.mu.Unlock()
		return nil, &api.VerificationRequiredError{Message: msg}
	}
	s.mu.Unlock()

	return t.executeInSession(req.Context(), storeID, proxy, s, req, originIdx, origin, bodyBytes, false)
}

func (t *Transport) doWithoutBrowserRouting(storeID, fallbackProxy string, req *http.Request, direct func(*http.Request) (*http.Response, error)) (*http.Response, error) {
	effectiveProxy := strings.TrimSpace(fallbackProxy)
	directFn := direct

	if t != nil && t.mgr != nil && strings.TrimSpace(storeID) != "" && storeID != "all" {
		store, err := t.lookupStore(storeID, fallbackProxy)
		if err != nil {
			return nil, &api.VerificationRequiredError{Message: fmt.Sprintf("读取店铺代理配置失败（已阻止直连防关联）: %v", err)}
		}
		hasAssignedProxy := (strings.TrimSpace(store.ProxyNodeID) != "" && store.ProxyNodeID != DirectProxyID) ||
			(strings.TrimSpace(store.ProxyURL) != "" && !strings.EqualFold(strings.TrimSpace(store.ProxyURL), DirectProxyURL) && strings.TrimSpace(store.ProxyURL) != DirectProxyID)
		if hasAssignedProxy {
			resolved, resErr := t.mgr.ResolveStoreProxy(req.Context(), store)
			if resErr != nil {
				return nil, &api.VerificationRequiredError{Message: fmt.Sprintf("代理线路不可用（已阻止直连防关联）: %v", resErr)}
			}
			if _, parseErr := api.ParseProxyURL(resolved); parseErr != nil {
				return nil, &api.VerificationRequiredError{Message: fmt.Sprintf("代理地址无效（已阻止直连防关联）: %v", parseErr)}
			}
			if resolved == "" {
				return nil, &api.VerificationRequiredError{Message: "代理节点未返回有效出口地址（已阻止直连防关联）"}
			}
			effectiveProxy = resolved
			if effectiveProxy != strings.TrimSpace(fallbackProxy) {
				proxyEndpoint := effectiveProxy
				directFn = func(r *http.Request) (*http.Response, error) {
					return api.DoWithProxy(proxyEndpoint, r)
				}
			}
		}
	}

	if effectiveProxy != "" {
		if _, parseErr := api.ParseProxyURL(effectiveProxy); parseErr != nil {
			return nil, &api.VerificationRequiredError{Message: fmt.Sprintf("代理地址无效（已阻止直连防关联）: %v", parseErr)}
		}
	}

	if t != nil && t.fallback != nil {
		return t.fallback(storeID, effectiveProxy, req, directFn)
	}
	return directFn(req)
}

func (t *Transport) executeInSession(
	ctx context.Context,
	storeID, fallbackProxy string,
	s *transportSession,
	req *http.Request,
	originIdx int,
	origin string,
	bodyBytes []byte,
	skipPauseOnChallenge bool,
) (*http.Response, error) {
	store, err := t.lookupStore(storeID, fallbackProxy)
	if err != nil {
		return nil, &api.VerificationRequiredError{Message: err.Error()}
	}

	cdpBaseURL, err := t.ensureSessionReady(ctx, store, s, false)
	if err != nil {
		// Never fall back to direct Go HTTP when fingerprint browser routing is enabled.
		return nil, &api.VerificationRequiredError{Message: err.Error()}
	}

	auth := ""
	if originIdx == 0 {
		auth = req.Header.Get("Authorization")
	}
	payload := cdpFetchPayload{
		Origin:        origin,
		Path:          req.URL.RequestURI(),
		Method:        req.Method,
		Body:          string(bodyBytes),
		Authorization: auth,
	}

	canRetrySession := req.Method == http.MethodGet || req.Method == http.MethodHead
	resp, targetID, fetchErr := t.dispatchFetch(ctx, s, cdpBaseURL, originIdx, origin, req, payload)
	if fetchErr != nil && canRetrySession && ctx.Err() == nil {
		// If the user closed the browser window or navigated the origin tab away,
		// recover the store's fingerprint browser session once for idempotent read requests.
		s.mu.Lock()
		s.targets[originIdx] = ""
		if !strings.HasPrefix(fetchErr.Error(), "antbrowser_fetch:") {
			s.debugPort = 0
			s.cdpBaseURL = ""
		}
		s.mu.Unlock()

		if recoveredBase, recErr := t.ensureSessionReady(ctx, store, s, false); recErr == nil {
			cdpBaseURL = recoveredBase
			resp, targetID, fetchErr = t.dispatchFetch(ctx, s, cdpBaseURL, originIdx, origin, req, payload)
		}
	}
	if fetchErr != nil {
		if ctx.Err() != nil {
			return nil, ctx.Err()
		}
		if strings.HasPrefix(fetchErr.Error(), "antbrowser_fetch:") {
			code := strings.TrimPrefix(fetchErr.Error(), "antbrowser_fetch:")
			if code == "origin" {
				return nil, errors.New("指纹浏览器接口页面未处于目标域名，请稍后重试或检查验证页")
			}
			return nil, fmt.Errorf("指纹浏览器请求失败（%s），请检查代理或网络", code)
		}
		return nil, fmt.Errorf("指纹浏览器实例通信失败，请检查该店铺浏览器状态: %w", fetchErr)
	}

	if strings.EqualFold(resp.Header.Get("Cf-Mitigated"), "challenge") {
		if skipPauseOnChallenge {
			return resp, nil
		}
		_ = resp.Body.Close()
		msg := fmt.Sprintf("店铺 [%s] 的指纹浏览器实例触发 Cloudflare 验证，请在该店铺浏览器窗口完成验证后点击“检查并恢复”", firstNonEmpty(store.Name, store.ID))
		s.mu.Lock()
		s.needsVerification = true
		s.verificationMessage = msg
		s.mu.Unlock()
		if targetID != "" {
			navigateAndActivateTarget(context.Background(), cdpBaseURL, targetID, origin+takealotInitialPaths[originIdx])
		}
		t.notifyVerification(storeID, true, msg)
		return nil, &api.VerificationRequiredError{Message: msg}
	}

	if resp.StatusCode == http.StatusUnauthorized && !skipPauseOnChallenge {
		msg := fmt.Sprintf("店铺 [%s] 授权已失效 (HTTP 401)，请更新 Authorization 后检查连接", firstNonEmpty(store.Name, store.ID))
		t.notifyVerification(storeID, true, msg)
	}
	return resp, nil
}

func (t *Transport) lookupStore(storeID, fallbackProxy string) (StoreRef, error) {
	if t.storeLookup != nil {
		return t.storeLookup(storeID)
	}
	return StoreRef{ID: storeID, Name: storeID, ProxyURL: fallbackProxy}, nil
}

func (t *Transport) ensureSessionReady(ctx context.Context, store StoreRef, s *transportSession, force bool) (string, error) {
	s.mu.Lock()
	cachedURL := s.cdpBaseURL
	cachedProfile := s.profileID
	cachedProxy := s.proxyURL
	cachedNodeID := s.proxyNodeID
	s.mu.Unlock()

	proxyChanged := cachedURL != "" && (cachedProxy != strings.TrimSpace(store.ProxyURL) || cachedNodeID != strings.TrimSpace(store.ProxyNodeID))
	profileChanged := cachedURL != "" && store.AntProfileID != "" && cachedProfile != store.AntProfileID

	if cachedURL != "" && !force && !proxyChanged && !profileChanged {
		return cachedURL, nil
	}

	runtimeCtx, cancel := context.WithTimeout(ctx, 50*time.Second)
	defer cancel()
	info, err := t.mgr.EnsureRuntimeSession(runtimeCtx, store, proxyChanged, t.saveBinding)
	if err != nil {
		return "", fmt.Errorf("无法通过内置指纹浏览器发起请求（已阻止直连防关联）: %w", err)
	}

	s.mu.Lock()
	if s.debugPort != info.DebugPort || s.profileID != info.ProfileID || proxyChanged {
		s.targets = [2]string{}
	}
	s.profileID = info.ProfileID
	s.proxyURL = strings.TrimSpace(store.ProxyURL)
	s.proxyNodeID = strings.TrimSpace(store.ProxyNodeID)
	s.debugPort = info.DebugPort
	s.cdpBaseURL = info.CDPBaseURL
	s.mu.Unlock()

	return info.CDPBaseURL, nil
}

func (t *Transport) dispatchFetch(
	ctx context.Context,
	s *transportSession,
	cdpBaseURL string,
	originIdx int,
	origin string,
	req *http.Request,
	payload cdpFetchPayload,
) (*http.Response, string, error) {
	s.mu.Lock()
	existingTarget := s.targets[originIdx]
	s.mu.Unlock()

	evalCtx, cancel := context.WithTimeout(ctx, 35*time.Second)
	defer cancel()

	target, err := ensureOriginTarget(evalCtx, cdpBaseURL, origin, takealotInitialPaths[originIdx], existingTarget)
	if err != nil {
		return nil, "", err
	}
	s.mu.Lock()
	s.targets[originIdx] = target.ID
	s.mu.Unlock()

	resp, err := evalFetchInPage(evalCtx, target.WebSocketDebuggerURL, req, payload)
	return resp, target.ID, err
}

// VerifyStore checks both Takealot API origins inside the store's dedicated
// Ant Browser instance and clears any Cloudflare verification pause once both
// endpoints return valid JSON responses.
func (t *Transport) VerifyStore(ctx context.Context, storeID, auth string) error {
	if t == nil || t.mgr == nil {
		return errors.New("指纹浏览器通道未就绪")
	}
	if strings.TrimSpace(storeID) == "" || storeID == "all" {
		return errors.New("请选择有效的店铺")
	}
	s := t.sessionFor(storeID)
	if err := s.acquire(ctx); err != nil {
		return err
	}
	defer s.release()

	for i, origin := range takealotOrigins {
		req, err := http.NewRequestWithContext(ctx, http.MethodGet, origin+takealotInitialPaths[i], nil)
		if err != nil {
			return err
		}
		if i == 0 {
			req.Header.Set("Authorization", api.FormatAuth(auth))
		}
		resp, err := t.executeInSession(ctx, storeID, "", s, req, i, origin, nil, true)
		if err != nil {
			s.mu.Lock()
			s.needsVerification = true
			s.verificationMessage = err.Error()
			s.mu.Unlock()
			t.notifyVerification(storeID, true, err.Error())
			return err
		}
		body, readErr := io.ReadAll(resp.Body)
		_ = resp.Body.Close()

		var data map[string]json.RawMessage
		valid := readErr == nil && json.Unmarshal(body, &data) == nil
		if i == 0 {
			var count int
			raw, ok := data["count"]
			valid = valid && ok && json.Unmarshal(raw, &count) == nil
		} else {
			raw, ok := data["buybox"]
			valid = valid && ok && string(raw) != "null"
		}
		if resp.StatusCode != http.StatusOK || !valid || strings.EqualFold(resp.Header.Get("Cf-Mitigated"), "challenge") {
			msg := "请在对应店铺的指纹浏览器窗口完成人工验证，再点击“检查并恢复”"
			if resp.StatusCode == http.StatusUnauthorized {
				msg = "店铺授权已失效 (HTTP 401)，请更新 Authorization"
			} else if resp.StatusCode == http.StatusTooManyRequests || resp.StatusCode == 420 {
				msg = "接口暂时限流，请稍后再检查"
			}
			s.mu.Lock()
			s.needsVerification = true
			s.verificationMessage = msg
			s.mu.Unlock()
			t.notifyVerification(storeID, true, msg)
			return fmt.Errorf("%s HTTP %d：%s", origin, resp.StatusCode, msg)
		}
	}

	s.mu.Lock()
	s.needsVerification = false
	s.verificationMessage = ""
	s.mu.Unlock()
	t.notifyVerification(storeID, false, "指纹浏览器会话验证通过，运行中的任务将重新比价")
	return nil
}
