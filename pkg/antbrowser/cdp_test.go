package antbrowser

import (
	"context"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"net/url"
	"path/filepath"
	"strconv"
	"strings"
	"sync"
	"testing"

	"github.com/gorilla/websocket"
	"takealot/pkg/api"
)

type fakeCDPInstance struct {
	mu      sync.Mutex
	server  *httptest.Server
	port    int
	targets map[string]*cdpTarget
	nextTab int
	calls   []cdpFetchPayload
	respond func(cdpFetchPayload) cdpFetchResult
	navs    []string
}

func newFakeCDPInstance(t *testing.T) *fakeCDPInstance {
	t.Helper()
	inst := &fakeCDPInstance{
		targets: map[string]*cdpTarget{},
	}
	upgrader := websocket.Upgrader{CheckOrigin: func(*http.Request) bool { return true }}
	inst.server = httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		wsBase := "ws://" + r.Host
		switch {
		case r.URL.Path == "/json/version":
			_ = json.NewEncoder(w).Encode(cdpVersion{WebSocketDebuggerURL: wsBase + "/devtools/browser/main"})
		case r.URL.Path == "/json/list":
			inst.mu.Lock()
			list := make([]cdpTarget, 0, len(inst.targets))
			for _, tgt := range inst.targets {
				list = append(list, *tgt)
			}
			inst.mu.Unlock()
			_ = json.NewEncoder(w).Encode(list)
		case r.URL.Path == "/devtools/browser/main":
			conn, err := upgrader.Upgrade(w, r, nil)
			if err != nil {
				return
			}
			defer conn.Close()
			for {
				var req struct {
					ID     int64           `json:"id"`
					Method string          `json:"method"`
					Params json.RawMessage `json:"params"`
				}
				if err := conn.ReadJSON(&req); err != nil {
					return
				}
				switch req.Method {
				case "Target.createTarget":
					var params struct {
						URL string `json:"url"`
					}
					_ = json.Unmarshal(req.Params, &params)
					inst.mu.Lock()
					inst.nextTab++
					tid := fmt.Sprintf("tab-%d", inst.nextTab)
					inst.targets[tid] = &cdpTarget{
						ID:                   tid,
						Type:                 "page",
						URL:                  params.URL,
						WebSocketDebuggerURL: wsBase + "/devtools/page/" + tid,
					}
					inst.mu.Unlock()
					_ = conn.WriteJSON(map[string]any{"id": req.ID, "result": map[string]any{"targetId": tid}})
				case "Target.activateTarget":
					_ = conn.WriteJSON(map[string]any{"id": req.ID, "result": map[string]any{}})
				default:
					_ = conn.WriteJSON(map[string]any{"id": req.ID, "result": map[string]any{}})
				}
			}
		case strings.HasPrefix(r.URL.Path, "/devtools/page/"):
			tid := strings.TrimPrefix(r.URL.Path, "/devtools/page/")
			conn, err := upgrader.Upgrade(w, r, nil)
			if err != nil {
				return
			}
			defer conn.Close()
			for {
				var req struct {
					ID     int64           `json:"id"`
					Method string          `json:"method"`
					Params json.RawMessage `json:"params"`
				}
				if err := conn.ReadJSON(&req); err != nil {
					return
				}
				switch req.Method {
				case "Page.getFrameTree":
					_ = conn.WriteJSON(map[string]any{
						"id": req.ID,
						"result": map[string]any{
							"frameTree": map[string]any{"frame": map[string]any{"id": "frame-" + tid}},
						},
					})
				case "Page.createIsolatedWorld":
					_ = conn.WriteJSON(map[string]any{
						"id":     req.ID,
						"result": map[string]any{"executionContextId": 42},
					})
				case "Page.navigate":
					var params struct {
						URL string `json:"url"`
					}
					_ = json.Unmarshal(req.Params, &params)
					inst.mu.Lock()
					inst.navs = append(inst.navs, params.URL)
					if tgt, ok := inst.targets[tid]; ok {
						tgt.URL = params.URL
					}
					inst.mu.Unlock()
					_ = conn.WriteJSON(map[string]any{"id": req.ID, "result": map[string]any{"frameId": "frame-" + tid}})
				case "Runtime.evaluate":
					var params struct {
						Expression string `json:"expression"`
						ContextID  int    `json:"contextId"`
					}
					_ = json.Unmarshal(req.Params, &params)
					if params.ContextID != 42 {
						_ = conn.WriteJSON(map[string]any{"id": req.ID, "error": map[string]any{"code": -32000, "message": "expected isolated world"}})
						continue
					}
					start := strings.Index(params.Expression, "const q = ") + len("const q = ")
					end := strings.Index(params.Expression[start:], ";\n") + start
					var payload cdpFetchPayload
					_ = json.Unmarshal([]byte(params.Expression[start:end]), &payload)

					inst.mu.Lock()
					inst.calls = append(inst.calls, payload)
					respond := inst.respond
					inst.mu.Unlock()

					var res cdpFetchResult
					if respond != nil {
						res = respond(payload)
					} else if payload.Origin == sellerOrigin {
						res = cdpFetchResult{
							Status:  200,
							Headers: map[string]string{"content-type": "application/json"},
							Body:    `{"count":12}`,
						}
					} else {
						res = cdpFetchResult{
							Status:  200,
							Headers: map[string]string{"content-type": "application/json"},
							Body:    `{"buybox":{"items":[{"price":199}]}}`,
						}
					}
					encoded, _ := json.Marshal(res)
					_ = conn.WriteJSON(map[string]any{
						"id": req.ID,
						"result": map[string]any{
							"result": map[string]any{"type": "string", "value": string(encoded)},
						},
					})
				default:
					_ = conn.WriteJSON(map[string]any{"id": req.ID, "result": map[string]any{}})
				}
			}
		default:
			w.WriteHeader(http.StatusNotFound)
		}
	}))
	t.Cleanup(inst.server.Close)
	u, _ := url.Parse(inst.server.URL)
	p, _ := strconv.Atoi(u.Port())
	inst.port = p
	return inst
}

func TestTransportRoutesPerStoreOverDedicatedEmbeddedCDP(t *testing.T) {
	cdpA := newFakeCDPInstance(t)
	cdpB := newFakeCDPInstance(t)

	mgr, err := NewManager(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}

	type startCall struct {
		storeID      string
		proxyURL     string
		forceRestart bool
	}
	var startMu sync.Mutex
	var startCalls []startCall
	mgr.embedded.testStart = func(_ context.Context, _ string, store StoreRef, _ []string, forceRestart, _ bool, saveBinding BindCallback) (*LaunchResult, error) {
		startMu.Lock()
		startCalls = append(startCalls, startCall{
			storeID:      store.ID,
			proxyURL:     store.ProxyURL,
			forceRestart: forceRestart,
		})
		startMu.Unlock()
		port := cdpA.port
		if store.ID == "shop-b" {
			port = cdpB.port
		}
		pid := EmbeddedProfileID(store.ID)
		code := EmbeddedLaunchCode(store.ID)
		if saveBinding != nil {
			_ = saveBinding(store.ID, pid, code)
		}
		return &LaunchResult{
			StoreID:     store.ID,
			ProfileID:   pid,
			ProfileName: "Takealot - " + store.Name,
			LaunchCode:  code,
			Running:     true,
			DebugPort:   port,
			DebugReady:  true,
			CDPURL:      fmt.Sprintf("http://127.0.0.1:%d", port),
		}, nil
	}

	var storesMu sync.Mutex
	stores := map[string]StoreRef{
		"shop-a": {ID: "shop-a", Name: "Shop A", ProxyURL: "socks5://127.0.0.1:1081"},
		"shop-b": {ID: "shop-b", Name: "Shop B", ProxyURL: "socks5://127.0.0.1:1082"},
	}
	lookup := func(id string) (StoreRef, error) {
		storesMu.Lock()
		defer storesMu.Unlock()
		st, ok := stores[id]
		if !ok {
			return StoreRef{}, errors.New("missing store")
		}
		return st, nil
	}
	saveBinding := func(storeID, profileID, launchCode string) error {
		storesMu.Lock()
		defer storesMu.Unlock()
		st := stores[storeID]
		st.AntProfileID = profileID
		st.AntLaunchCode = launchCode
		stores[storeID] = st
		return nil
	}

	var verEvents []struct {
		storeID  string
		required bool
	}
	transport := NewTransport(mgr, lookup, saveBinding, func(storeID string, required bool, _ string) {
		verEvents = append(verEvents, struct {
			storeID  string
			required bool
		}{storeID, required})
	}, nil)

	pool := api.NewClientPool()
	pool.SetRequestTransport(transport.Do)
	clientA := pool.GetOrCreate("shop-a", "secret-a", "socks5://127.0.0.1:1081")
	clientB := pool.GetOrCreate("shop-b", "secret-b", "socks5://127.0.0.1:1082")

	// Execute seller PATCH on A, seller GET on B, and public GET on B; verify strict per-instance isolation.
	if err := clientA.UpdateOfferPrice("224068784", 299); err != nil {
		t.Fatalf("client A PATCH via embedded CDP failed: %v", err)
	}
	if count, err := clientB.GetOfficialOffersCount(); err != nil || count != 12 {
		t.Fatalf("client B GetOfficialOffersCount via embedded CDP failed: count=%d err=%v", count, err)
	}
	reqPubB, _ := http.NewRequest(http.MethodGet, publicOrigin+"/rest/v-1-16-0/product-details/PLID98958583?platform=desktop", nil)
	reqPubB.Header.Set("Authorization", "Key should-never-leak")
	respB, err := transport.Do("shop-b", "socks5://127.0.0.1:1082", reqPubB, func(*http.Request) (*http.Response, error) {
		t.Fatal("must not fall back to direct HTTP")
		return nil, nil
	})
	if err != nil {
		t.Fatalf("client B public GET via embedded CDP failed: %v", err)
	}
	_ = respB.Body.Close()

	if len(cdpA.calls) != 1 || cdpA.calls[0].Method != "PATCH" || cdpA.calls[0].Authorization != "Key secret-a" {
		t.Fatalf("unexpected CDP A calls: %+v", cdpA.calls)
	}
	if len(cdpB.calls) != 2 || cdpB.calls[0].Authorization != "Key secret-b" || cdpB.calls[1].Origin != publicOrigin || cdpB.calls[1].Authorization != "" {
		t.Fatalf("unexpected CDP B calls (or leaked auth): %+v", cdpB.calls)
	}

	// Verify binary PDF payload round-trips intact through base64 decoding.
	pdfBytes := []byte("%PDF-1.4\x00\xffbinary-invoice")
	cdpA.mu.Lock()
	cdpA.respond = func(cdpFetchPayload) cdpFetchResult {
		return cdpFetchResult{
			Status:   200,
			Headers:  map[string]string{"content-type": "application/pdf"},
			Body:     base64.StdEncoding.EncodeToString(pdfBytes),
			IsBase64: true,
		}
	}
	cdpA.mu.Unlock()
	pdfReq, _ := http.NewRequest(http.MethodGet, sellerOrigin+"/v2/sales/orders/123/invoices/1", nil)
	pdfReq.Header.Set("Authorization", "Key secret-a")
	pdfResp, err := transport.Do("shop-a", "", pdfReq, nil)
	if err != nil {
		t.Fatalf("PDF fetch failed: %v", err)
	}
	gotPDF, _ := io.ReadAll(pdfResp.Body)
	_ = pdfResp.Body.Close()
	if string(gotPDF) != string(pdfBytes) {
		t.Fatalf("PDF bytes corrupted: got %x want %x", gotPDF, pdfBytes)
	}

	// Verify Cloudflare challenge pauses the store, blocks writes without replaying, and VerifyStore resumes.
	cdpA.mu.Lock()
	cdpA.respond = func(cdpFetchPayload) cdpFetchResult {
		return cdpFetchResult{
			Status:  403,
			Headers: map[string]string{"content-type": "text/html", "cf-mitigated": "challenge"},
			Body:    "<html>Just a moment...</html>",
		}
	}
	cdpA.mu.Unlock()
	err = clientA.UpdateOfferPrice("224068784", 250)
	var verErr *api.VerificationRequiredError
	if !errors.As(err, &verErr) {
		t.Fatalf("expected VerificationRequiredError on challenge, got %v", err)
	}
	callsAfterChallenge := len(cdpA.calls)
	if err := clientA.UpdateOfferPrice("224068784", 240); !errors.As(err, &verErr) || len(cdpA.calls) != callsAfterChallenge {
		t.Fatalf("paused store must block subsequent writes without dispatching: err=%v calls=%d", err, len(cdpA.calls))
	}
	if len(cdpA.navs) == 0 {
		t.Fatal("expected challenged tab to navigate/activate for user verification")
	}

	// Clear challenge and verify recovery.
	cdpA.mu.Lock()
	cdpA.respond = nil
	cdpA.mu.Unlock()
	if err := transport.VerifyStore(context.Background(), "shop-a", "secret-a"); err != nil {
		t.Fatalf("VerifyStore failed after challenge cleared: %v", err)
	}
	if len(verEvents) != 2 || !verEvents[0].required || verEvents[1].required {
		t.Fatalf("unexpected verification events: %+v", verEvents)
	}

	// Changing store A's proxy must trigger forceRestart with the new proxy.
	storesMu.Lock()
	stA := stores["shop-a"]
	stA.ProxyURL = "socks5://127.0.0.1:2081"
	stores["shop-a"] = stA
	storesMu.Unlock()
	if err := clientA.UpdateOfferPrice("224068784", 260); err != nil {
		t.Fatalf("relaunch on proxy change failed: %v", err)
	}
	startMu.Lock()
	last := startCalls[len(startCalls)-1]
	startMu.Unlock()
	if !last.forceRestart || last.proxyURL != "socks5://127.0.0.1:2081" {
		t.Fatalf("proxy change did not restart embedded instance with new proxy: %+v", last)
	}
}

func TestTransportNeverFallsBackToDirectWhenKernelMissing(t *testing.T) {
	mgr, err := NewManager(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	missing := filepath.Join(t.TempDir(), "does-not-exist")
	if _, err := mgr.UpdateConfig(ConfigPatch{ChromePath: &missing}); err != nil {
		t.Fatal(err)
	}
	directCalled := false
	transport := NewTransport(mgr, nil, nil, nil, func(_ string, _ string, req *http.Request, direct func(*http.Request) (*http.Response, error)) (*http.Response, error) {
		directCalled = true
		return direct(req)
	})
	req, _ := http.NewRequest(http.MethodGet, sellerOrigin+"/v2/offers/count", nil)
	_, err = transport.Do("shop-a", "", req, func(*http.Request) (*http.Response, error) {
		directCalled = true
		return &http.Response{StatusCode: 200, Body: http.NoBody}, nil
	})
	var verErr *api.VerificationRequiredError
	if !errors.As(err, &verErr) || directCalled {
		t.Fatalf("missing kernel must block direct fallback: err=%v directCalled=%v", err, directCalled)
	}

	// Explicitly disabling RouteAPITraffic restores fallback transport.
	disable := false
	if _, err := mgr.UpdateConfig(ConfigPatch{RouteAPITraffic: &disable}); err != nil {
		t.Fatal(err)
	}
	resp, err := transport.Do("shop-a", "", req, func(*http.Request) (*http.Response, error) {
		directCalled = true
		return &http.Response{StatusCode: 200, Body: http.NoBody}, nil
	})
	if err != nil || !directCalled {
		t.Fatalf("disabled RouteAPITraffic should use fallback: err=%v directCalled=%v", err, directCalled)
	}
	_ = resp.Body.Close()
}

func TestDisabledBrowserRoutingStillFailsClosedOnBrokenProxyNode(t *testing.T) {
	mgr, err := NewManager(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	disable := false
	if _, err := mgr.UpdateConfig(ConfigPatch{RouteAPITraffic: &disable}); err != nil {
		t.Fatal(err)
	}

	// Case 1: Proxy pool resolver returns an error (e.g., node deleted / sing-box missing) -> must block direct!
	mgr.SetProxyResolver(
		func(_ context.Context, nodeID, _ string) (string, string, error) {
			if nodeID == "node_broken" {
				return "", "", errors.New("节点不可用")
			}
			return "http://127.0.0.1:18999", "ZA-01", nil
		},
		nil,
	)

	fallbackCalled := false
	directCalled := false
	var gotFallbackProxy string
	transport := NewTransport(
		mgr,
		func(storeID string) (StoreRef, error) {
			if storeID == "broken-shop" {
				return StoreRef{ID: storeID, Name: "Broken", ProxyNodeID: "node_broken"}, nil
			}
			return StoreRef{ID: storeID, Name: "OK", ProxyNodeID: "node_ok"}, nil
		},
		nil,
		nil,
		func(_ string, proxy string, req *http.Request, _ func(*http.Request) (*http.Response, error)) (*http.Response, error) {
			fallbackCalled = true
			gotFallbackProxy = proxy
			return &http.Response{StatusCode: 200, Body: http.NoBody}, nil
		},
	)

	req, _ := http.NewRequest(http.MethodGet, sellerOrigin+"/v2/offers/count", nil)
	_, err = transport.Do("broken-shop", "", req, func(*http.Request) (*http.Response, error) {
		directCalled = true
		return &http.Response{StatusCode: 200, Body: http.NoBody}, nil
	})
	var verErr *api.VerificationRequiredError
	if !errors.As(err, &verErr) || fallbackCalled || directCalled {
		t.Fatalf("broken proxy node must fail closed even with RouteAPITraffic=false: err=%v fallback=%v direct=%v", err, fallbackCalled, directCalled)
	}

	// Case 2: Valid proxy pool node passes resolved sing-box loopback URL to fallback.
	resp, err := transport.Do("ok-shop", "", req, func(*http.Request) (*http.Response, error) {
		directCalled = true
		return &http.Response{StatusCode: 200, Body: http.NoBody}, nil
	})
	if err != nil || !fallbackCalled || directCalled || gotFallbackProxy != "http://127.0.0.1:18999" {
		t.Fatalf("expected resolved sing-box proxy passed to fallback: err=%v fallback=%v direct=%v proxy=%q", err, fallbackCalled, directCalled, gotFallbackProxy)
	}
	_ = resp.Body.Close()
}
