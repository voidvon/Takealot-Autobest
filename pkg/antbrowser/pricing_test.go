package antbrowser

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"net/url"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"takealot/pkg/api"
	"takealot/pkg/config"
	"takealot/pkg/db"
	"takealot/pkg/engine"
)

type queuedPatchBody struct {
	io.ReadCloser
	ready chan struct{}
}

func (b queuedPatchBody) Close() error { close(b.ready); return b.ReadCloser.Close() }

func managerWithMockBrowser(t *testing.T, c *fakeCDPInstance) *Manager {
	m, e := NewManager(t.TempDir())
	if e != nil {
		t.Fatal(e)
	}
	t.Cleanup(m.Close)
	m.embedded.testStart = func(_ context.Context, _ string, s StoreRef, _ []string, _, _ bool, _ BindCallback) (*LaunchResult, error) {
		registerFakeInstance(m, s.ID, c.port)
		return &LaunchResult{StoreID: s.ID, ProfileID: EmbeddedProfileID(s.ID), DebugPort: c.port, CDPURL: c.server.URL, Running: true, DebugReady: true}, nil
	}
	return m
}

func TestAutomaticPriceRecheckedAfterProxyLookup(t *testing.T) {
	m, err := NewManager(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	defer m.Close()
	disabled := false
	if _, err = m.UpdateConfig(ConfigPatch{RouteAPITraffic: &disabled}); err != nil {
		t.Fatal(err)
	}
	current := true
	m.SetProxyResolver(func(context.Context, string, string) (string, string, error) {
		current = false
		return "", "", nil
	}, nil)
	tr := NewTransport(m, nil, nil, nil, nil)
	pool := api.NewClientPool()
	pool.SetRequestTransport(func(id, proxy string, r *http.Request, _ func(*http.Request) (*http.Response, error)) (*http.Response, error) {
		return tr.Do(id, proxy, r, func(*http.Request) (*http.Response, error) {
			t.Fatal("stale write reached direct transport")
			return nil, nil
		})
	})
	err = pool.GetOrCreate("shop", "fixture", "").UpdateOfferPriceIfCurrent("123", 120, func() bool { return current })
	if current || !errors.Is(err, api.ErrPriceChanged) {
		t.Fatalf("guard did not block obsolete price: %v", err)
	}
}

func TestQueuedRepriceIsInvalidatedBeforeBrowserDispatch(t *testing.T) {
	for _, mode := range []string{"floor", "ceiling", "deselect", "pause", "stop"} {
		t.Run(mode, func(t *testing.T) {
			t.Parallel()
			database, err := db.New(filepath.Join(t.TempDir(), "pricing.db"))
			if err != nil {
				t.Fatal(err)
			}
			defer database.Close()
			store, err := database.EnsureDefaultStore("fixture", 1, 1, 5, 1, 1000, 120)
			if err != nil {
				t.Fatal(err)
			}
			const key = "111/222"
			if err = database.SaveStoreTargets(store.ID, map[string]config.Target{key: {Selected: true, MinPrice: 100}}); err != nil {
				t.Fatal(err)
			}
			c := newFakeCDPInstance(t)
			m := managerWithMockBrowser(t, c)
			pool := api.NewClientPool()
			eng := engine.NewEngine(nil, pool, database, nil)
			tr := NewTransport(m, nil, nil, eng.SetVerificationRequired, nil)
			ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
			defer cancel()
			session := tr.sessionFor(store.ID)
			queued := make(chan struct{})
			done := make(chan error, 1)
			c.respond = func(p cdpFetchPayload) cdpFetchResult {
				u, _ := url.Parse(p.Path)
				var data any
				switch u.Path {
				case "/v2/seller":
					data = map[string]any{"seller_id": 123, "display_name": "test"}
				case "/v2/offers/detailed":
					data = map[string]any{"offers": []api.OfferItem{{OfferID: 987, TSINID: 111, TSIN: api.TSINInfo{ProductlineID: 222, Title: "Test"}, SellingPrice: 300}}}
				case "/1/catalogue/mpv/search":
					data = map[string]any{"results": []map[string]any{{"tsinId": 111, "bestPrice": 121, "competingOffers": 2}}}
				case "/rest/v-1-16-0/product-details/PLID222":
					data = map[string]any{"buybox": api.PublicBuybox{TSINID: 111, ItemsType: "multi", Items: []api.PublicBuyboxItem{{Price: 300, SellerID: "123"}, {Price: 121, SellerID: "456"}}}}
				case "/v2/offers/offer/987":
					return cdpFetchResult{Status: 204}
				default:
					t.Errorf("unexpected path %s", u.Path)
				}
				body, _ := json.Marshal(data)
				return cdpFetchResult{Status: 200, Body: string(body)}
			}

			pool.SetRequestTransport(func(id, proxy string, r *http.Request, direct func(*http.Request) (*http.Response, error)) (*http.Response, error) {
				if r.Method == http.MethodPatch {
					r.Body = queuedPatchBody{r.Body, queued}
				}
				resp, err := tr.Do(id, proxy, r, direct)
				// Simulate another request occupying this store's queue between the
				// quote and the automatic PATCH. Release only after the edit commits.
				if strings.Contains(r.URL.Path, "product-details") && err == nil {
					if err := session.acquire(ctx); err != nil {
						return nil, err
					}
				}
				if r.Method == http.MethodPatch {
					done <- err
				}
				return resp, err
			})
			if ok, msg := eng.StartReprice(store.ID); !ok {
				t.Fatal(msg)
			}
			defer eng.StopReprice(store.ID)
			select {
			case <-queued:
			case <-ctx.Done():
				t.Fatal("PATCH not queued", eng.GetRecentLogs())
			}
			want := api.ErrPriceChanged
			switch mode {
			case "floor":
				err = database.SaveStoreTargetPrices(store.ID, map[string]config.Target{key: {MinPrice: 210}})
			case "ceiling":
				err = database.SaveStoreTargetPrices(store.ID, map[string]config.Target{key: {MinPrice: 100, MaxPrice: 110}})
			case "deselect":
				err = database.SaveBatchTargets(map[string]map[string]config.Target{store.ID: {key: {MinPrice: 100, Selected: false}}})
			case "pause":
				if ok, msg := eng.PauseReprice(store.ID); !ok {
					t.Fatal(msg)
				}
				want = context.Canceled
			case "stop":
				eng.StopReprice(store.ID)
				want = context.Canceled
			}
			session.release()
			if err != nil {
				t.Fatal(err)
			}
			select {
			case got := <-done:
				if !errors.Is(got, want) {
					t.Fatalf("expected %v, got %v", want, got)
				}
			case <-ctx.Done():
				t.Fatal(ctx.Err())
			}
			c.mu.Lock()
			defer c.mu.Unlock()
			for _, p := range c.calls {
				if p.Method == http.MethodPatch {
					t.Errorf("obsolete write dispatched: %s", p.Body)
				}
			}
		})
	}
}
