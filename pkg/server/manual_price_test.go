package server

import (
	"io"
	"net/http"
	"strings"
	"testing"

	"takealot/pkg/api"
	"takealot/pkg/db"
)

func TestManualPriceRecheckedBeforeDispatch(t *testing.T) {
	for _, tc := range []struct {
		name, path, body string
		duringLookup     bool
	}{
		{"repricer", "official/offers/update", `{"tsin_id":"111","selling_price":120,"target_key":"111/222"}`, true},
		{"catalog", "official/offers/update", `{"offer_id":"987","tsin_id":"111","selling_price":120}`, false},
		{"sales", "fulfillment/offer/quick-update", `{"tsin":"111","selling_price":120}`, false},
		{"offer id only", "official/offers/update", `{"offer_id":"987","selling_price":120}`, false},
	} {
		for _, bound := range []string{"floor", "ceiling"} {
			t.Run(tc.name+"/"+bound, func(t *testing.T) {
				t.Parallel()
				s := workspaceServer(t)
				if err := s.db.SaveStore(db.Store{ID: "branch", Name: "Fixture", Authorization: "fixture"}); err != nil {
					t.Fatal(err)
				}
				if err := s.db.SaveStoreCachedOffers("branch", []db.CachedOffer{{Key: "111/222", PLID: "222", TSINID: "111", SellingPrice: 300}}); err != nil {
					t.Fatal(err)
				}
				// Manual editing honors saved limits even for an unselected variant.
				workspaceRequest(t, s, "POST", "targets", `{"111/222":{"min_price":100,"max_price":400}}`, 200, "branch")
				edited := false
				edit := func() {
					body := `{"items":[{"key":"111/222","min_price":210,"max_price":400}]}`
					if bound == "ceiling" {
						body = `{"items":[{"key":"111/222","min_price":100,"max_price":110}]}`
					}
					workspaceRequest(t, s, "POST", "targets/prices", body, 200, "branch")
					edited = true
				}
				s.clientPool.SetRequestTransport(func(_, _ string, r *http.Request, _ func(*http.Request) (*http.Response, error)) (*http.Response, error) {
					if r.Method == "GET" {
						if tc.duringLookup {
							edit()
						}
						data := `{"offer_id":987,"tsin_id":111}`
						if r.URL.Path == "/v2/offers/detailed" {
							data = `{"offers":[` + data + `]}`
						}
						return &http.Response{StatusCode: 200, Body: io.NopCloser(strings.NewReader(data))}, nil
					}
					if tc.duringLookup {
						t.Fatal("stale price passed the rate limiter")
					}
					edit()
					if err := api.CheckPriceGuard(r.Context()); err != nil {
						return nil, err
					}
					t.Fatal("out-of-range price dispatched")
					return nil, http.ErrNotSupported
				})
				workspaceRequest(t, s, "POST", tc.path, tc.body, 409, "branch")
				cached, err := s.db.LoadStoreCachedOffers("branch")
				if !edited || err != nil || len(cached) != 1 || cached[0].SellingPrice != 300 {
					t.Fatalf("edited=%v cache=%+v err=%v", edited, cached, err)
				}
			})
		}
	}
}
