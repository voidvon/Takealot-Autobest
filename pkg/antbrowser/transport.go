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

	mu          sync.Mutex
	generation  uint64
	instance    *embeddedInstance
	profileID   string
	proxyURL    string
	proxyNodeID string
	debugPort   int
	cdpBaseURL  string
	targets     [2]string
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
	mgr         *Manager
	storeLookup StoreLookupFunc
	saveBinding BindCallback
	fallback    api.RequestTransport

	mu       sync.Mutex
	sessions map[string]*transportSession
}

func NewTransport(mgr *Manager, storeLookup StoreLookupFunc, saveBinding BindCallback, onVerification VerificationCallback, fallback api.RequestTransport) *Transport {
	if mgr != nil {
		mgr.verification.mu.Lock()
		mgr.verification.publish = onVerification
		mgr.verification.mu.Unlock()
	}
	return &Transport{
		mgr:         mgr,
		storeLookup: storeLookup,
		saveBinding: saveBinding,
		fallback:    fallback,
		sessions:    make(map[string]*transportSession),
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
	s.generation++
	s.instance = nil
	s.debugPort = 0
	s.cdpBaseURL = ""
	s.targets = [2]string{}
	s.mu.Unlock()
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

	if state := t.mgr.browserVerification(storeID); state.NeedsVerification {
		return nil, &api.VerificationRequiredError{Message: state.Message}
	}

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
		resolved, resErr := t.mgr.ResolveStoreProxy(req.Context(), store)
		if resErr != nil {
			return nil, &api.VerificationRequiredError{Message: fmt.Sprintf("代理线路不可用（已阻止直连防关联）: %v", resErr)}
		}
		effectiveProxy = resolved
		if effectiveProxy != strings.TrimSpace(fallbackProxy) {
			directFn = func(r *http.Request) (*http.Response, error) {
				return api.DoWithProxy(effectiveProxy, r)
			}
		}
	}

	if effectiveProxy != "" {
		if _, parseErr := api.ParseProxyURL(effectiveProxy); parseErr != nil {
			return nil, &api.VerificationRequiredError{Message: fmt.Sprintf("代理地址无效（已阻止直连防关联）: %v", parseErr)}
		}
	}

	send := func(r *http.Request) (*http.Response, error) {
		if err := api.CheckPriceGuard(r.Context()); err != nil {
			return nil, err
		}
		return directFn(r)
	}
	if t != nil && t.fallback != nil {
		return t.fallback(storeID, effectiveProxy, req, send)
	}
	return send(req)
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
	s.mu.Lock()
	generation := s.generation
	s.mu.Unlock()
	store, cdpBaseURL, err := t.ensureSessionReady(ctx, storeID, fallbackProxy, s, generation)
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
	resp, targetID, fetchErr := t.dispatchFetch(ctx, storeID, s, cdpBaseURL, originIdx, origin, req, payload)
	if fetchErr != nil && canRetrySession && ctx.Err() == nil {
		// If the user closed the browser window or navigated the origin tab away,
		// recover the store's fingerprint browser session once for idempotent read requests.
		s.mu.Lock()
		s.targets[originIdx] = ""
		if !strings.HasPrefix(fetchErr.Error(), "antbrowser_fetch:") {
			s.instance = nil
			s.debugPort = 0
			s.cdpBaseURL = ""
		}
		s.mu.Unlock()

		store, cdpBaseURL, err = t.ensureSessionReady(ctx, storeID, fallbackProxy, s, generation)
		if err != nil {
			return nil, &api.VerificationRequiredError{Message: err.Error()}
		}
		resp, targetID, fetchErr = t.dispatchFetch(ctx, storeID, s, cdpBaseURL, originIdx, origin, req, payload)
	}
	if fetchErr != nil {
		if ctx.Err() != nil {
			return nil, ctx.Err()
		}
		if errors.Is(fetchErr, api.ErrPriceChanged) {
			return nil, fetchErr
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
		t.mgr.setVerification(storeID, true, true, msg)
		if targetID != "" {
			navigateAndActivateTarget(context.Background(), cdpBaseURL, targetID, origin+takealotInitialPaths[originIdx])
		}
		return nil, &api.VerificationRequiredError{Message: msg}
	}

	if resp.StatusCode == http.StatusUnauthorized && !skipPauseOnChallenge {
		msg := fmt.Sprintf("店铺 [%s] 授权已失效 (HTTP 401)，请更新 Authorization 后检查连接", firstNonEmpty(store.Name, store.ID))
		t.mgr.setVerification(storeID, true, true, msg)
	}
	return resp, nil
}

func (t *Transport) lookupStore(storeID, fallbackProxy string) (StoreRef, error) {
	if t.storeLookup != nil {
		return t.storeLookup(storeID)
	}
	return StoreRef{ID: storeID, Name: storeID, ProxyURL: fallbackProxy}, nil
}

func (t *Transport) ensureSessionReady(ctx context.Context, storeID, fallbackProxy string, s *transportSession, generation uint64) (StoreRef, string, error) {
	lock := t.mgr.lockStore(storeID)
	lock.Lock()
	defer lock.Unlock()

	// Look up the current route under the launch lock on every attempt. A
	// reset invalidates even a read that was already waiting to recover.
	s.mu.Lock()
	changed := s.generation != generation
	s.mu.Unlock()
	if changed {
		return StoreRef{}, "", errInstanceChanged
	}
	store, err := t.lookupStore(storeID, fallbackProxy)
	if err != nil {
		return StoreRef{}, "", err
	}
	if store.ID != storeID {
		return StoreRef{}, "", errInstanceChanged
	}
	// A node ID can outlive a subscription change or a restarted listener.
	// Resolve before reusing the browser and compare the actual endpoint.
	runtimeCtx, cancel := context.WithTimeout(ctx, 50*time.Second)
	defer cancel()
	resolved, err := t.mgr.resolveStoreForLaunch(runtimeCtx, store)
	if err != nil {
		t.ResetStore(store.ID)
		return store, "", fmt.Errorf("代理线路不可用（已阻止直连防关联）: %w", err)
	}
	s.mu.Lock()
	if s.generation != generation {
		s.mu.Unlock()
		return store, "", errInstanceChanged
	}
	cachedURL := s.cdpBaseURL
	cachedInstance, cachedPort := s.instance, s.debugPort
	cachedProfile := s.profileID
	cachedProxy := s.proxyURL
	cachedNodeID := s.proxyNodeID
	s.mu.Unlock()

	proxyChanged := cachedURL != "" && (cachedProxy != resolved.ProxyURL || cachedNodeID != resolved.ProxyNodeID)
	profileChanged := cachedURL != "" && store.AntProfileID != "" && cachedProfile != store.AntProfileID

	if cachedURL != "" && !proxyChanged && !profileChanged &&
		t.mgr.embedded.current(store.ID, cachedInstance, cachedPort) {
		return store, cachedURL, nil
	}

	info, err := t.mgr.startRuntimeLocked(runtimeCtx, resolved, proxyChanged, t.saveBinding)
	if err != nil {
		return store, "", fmt.Errorf("无法通过内置指纹浏览器发起请求（已阻止直连防关联）: %w", err)
	}

	instance := t.mgr.embedded.get(store.ID)
	if !t.mgr.embedded.current(store.ID, instance, info.DebugPort) {
		t.ResetStore(store.ID)
		return store, "", errors.New("店铺浏览器实例已退出，请重新启动")
	}
	s.mu.Lock()
	if s.generation != generation {
		s.mu.Unlock()
		return store, "", errInstanceChanged
	}
	if s.instance != instance || s.debugPort != info.DebugPort || s.profileID != info.ProfileID || proxyChanged {
		s.targets = [2]string{}
	}
	s.instance = instance
	s.profileID = info.ProfileID
	s.proxyURL = resolved.ProxyURL
	s.proxyNodeID = resolved.ProxyNodeID
	s.debugPort = info.DebugPort
	s.cdpBaseURL = info.CDPBaseURL
	s.mu.Unlock()

	return store, info.CDPBaseURL, nil
}

func (t *Transport) dispatchFetch(
	ctx context.Context,
	storeID string,
	s *transportSession,
	cdpBaseURL string,
	originIdx int,
	origin string,
	req *http.Request,
	payload cdpFetchPayload,
) (*http.Response, string, error) {
	s.mu.Lock()
	instance, port := s.instance, s.debugPort
	existingTarget := s.targets[originIdx]
	s.mu.Unlock()
	current := func() bool {
		s.mu.Lock()
		valid := s.instance == instance && s.cdpBaseURL == cdpBaseURL
		s.mu.Unlock()
		return valid && t.mgr.embedded.current(storeID, instance, port)
	}
	if !current() {
		return nil, "", errInstanceChanged
	}

	evalCtx, cancel := context.WithTimeout(ctx, 35*time.Second)
	defer cancel()

	target, err := ensureOriginTarget(evalCtx, cdpBaseURL, origin, takealotInitialPaths[originIdx], existingTarget)
	if err != nil {
		return nil, "", err
	}
	s.mu.Lock()
	s.targets[originIdx] = target.ID
	s.mu.Unlock()

	resp, err := evalFetchInPage(evalCtx, target.WebSocketDebuggerURL, req, payload, current)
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
			t.mgr.setVerification(storeID, true, true, err.Error())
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
			t.mgr.setVerification(storeID, true, true, msg)
			return fmt.Errorf("%s HTTP %d：%s", origin, resp.StatusCode, msg)
		}
	}

	t.mgr.setVerification(storeID, true, false, "指纹浏览器会话验证通过，运行中的任务将重新比价")
	return nil
}
