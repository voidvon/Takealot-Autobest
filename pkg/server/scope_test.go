package server

import (
	"encoding/json"
	"fmt"
	"net/http/httptest"
	"path/filepath"
	"strings"
	"testing"

	"takealot/pkg/api"
	"takealot/pkg/config"
	"takealot/pkg/db"
	"takealot/pkg/engine"
)

func workspaceServer(t *testing.T) *Server {
	t.Helper()
	dir := t.TempDir()
	d, err := db.New(filepath.Join(dir, "workspace.db"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { d.Close() })
	for _, id := range []string{"default", "branch"} {
		if err := d.SaveStore(db.Store{ID: id, Name: id, IntervalMinutes: 11, MinPriceRatio: 1.75}); err != nil {
			t.Fatal(err)
		}
	}
	pool := api.NewClientPool()
	cfg := config.NewManager(dir)
	return NewServer(cfg, pool, engine.NewEngine(cfg, pool, d, nil), d, nil, nil, nil, nil, "test")
}

func workspaceRequest(t *testing.T, s *Server, method, path, body string, code int, ids ...string) string {
	t.Helper()
	r := httptest.NewRequest(method, "http://localhost/api/"+path, strings.NewReader(body))
	for _, id := range ids {
		r.Header.Add("X-Store-Id", id)
	}
	w := httptest.NewRecorder()
	s.Handler().ServeHTTP(w, r)
	if w.Code != code {
		t.Fatalf("%s %s %q expected %d: %d %s", method, path, ids, code, w.Code, w.Body.String())
	}
	return w.Body.String()
}

func TestInvalidStoreCannotReachBusinessHandlers(t *testing.T) {
	s := workspaceServer(t)
	for _, path := range []string{
		"config", "targets", "test_auth", "stores/sync", "follow/start", "follow/preview", "targets/prices",
		"reprice/start", "reprice/pause", "reprice/stop",
		"official/offers/create", "official/offers/update", "official/offers/status", "official/offers/batch",
		"fulfillment/shipments/create", "fulfillment/shipments/delete", "fulfillment/shipments/status",
		"fulfillment/shipments/item/update", "fulfillment/offer/quick-update",
		"fulfillment/bookings/create", "fulfillment/bookings/status", "fulfillment/bookings/delete",
	} {
		t.Run(path, func(t *testing.T) {
			for _, ids := range [][]string{nil, {""}, {"all"}, {" "}, {"default", "branch"}} {
				workspaceRequest(t, s, "POST", path, "{}", 400, ids...)
			}
			workspaceRequest(t, s, "POST", path, "{}", 404, "absent")
			workspaceRequest(t, s, "POST", path+"?store_id=branch", "{}", 400, "default")
			workspaceRequest(t, s, "POST", path, `{"store_id":"branch"}`, 400, "default")
		})
	}
	for _, path := range []string{"config", "offers", "targets", "reprice/status", "logs/history", "reprice/history", "follow/history", "official/offers/batch/list", "fulfillment/bookings", "fulfillment/shipments"} {
		workspaceRequest(t, s, "GET", path, "", 400)
		workspaceRequest(t, s, "GET", path, "", 404, "absent")
		workspaceRequest(t, s, "GET", path+"?store_id=default&store_id=branch", "", 400)
	}
	for _, path := range []string{"config", "stores/detail", "official/offers", "official/offers/all", "official/sales", "official/sales/orders/invoices", "fulfillment/shipments", "fulfillment/bookings"} {
		workspaceRequest(t, s, "GET", path, "", 400, "all")
	}
	workspaceRequest(t, s, "POST", "official/offers/update", `{"store_id":"branch","tsin_id":"1","min_price":91}`, 400, "all")
	workspaceRequest(t, s, "POST", "targets", `{"sku":{"store_id":"branch","min_price":91}}`, 400, "default")
	workspaceRequest(t, s, "PUT", "stores?store_id=branch", `{"id":"default","group":"bad"}`, 400, "default")
	workspaceRequest(t, s, "DELETE", "stores?id=default&store_id=branch", "", 400)
	workspaceRequest(t, s, "POST", "reprice/stop_all", "", 400, "branch")
	if s.clientPool.Get("default") != nil || s.clientPool.Get("branch") != nil {
		t.Fatal("unexpected seller API client")
	}
	for _, id := range []string{"default", "branch"} {
		st, err := s.db.GetStore(id)
		if err != nil || st.Group != "" || st.IntervalMinutes != 11 {
			t.Fatalf("modified store %s: %+v %v", id, st, err)
		}
		if n, err := s.db.CountStoreTargets(id); err != nil || n != 0 {
			t.Fatal("wrote unexpected targets")
		}
	}
}

func TestOverviewAndStoreOwnership(t *testing.T) {
	s := workspaceServer(t)
	for _, id := range []string{"default", "branch"} {
		if err := s.db.SaveStoreCachedOffers(id, []db.CachedOffer{{Key: "same", Title: id}}); err != nil {
			t.Fatal(err)
		}
	}
	workspaceRequest(t, s, "POST", "targets", `{"same":{"min_price":19}}`, 200, "branch")
	var offers struct {
		Offers []OfferViewModel `json:"offers"`
	}
	raw := workspaceRequest(t, s, "GET", "offers", "", 200, "all")
	if err := json.Unmarshal([]byte(raw), &offers); err != nil || len(offers.Offers) != 2 {
		t.Fatalf("overview: %s %v", raw, err)
	}
	for _, row := range offers.Offers {
		if row.Title != row.StoreID || row.MinPrice != map[string]int{"default": 0, "branch": 19}[row.StoreID] {
			t.Fatalf("mixed offer: %+v", row)
		}
	}
	workspaceRequest(t, s, "POST", "targets/batch", `{"stores":{"default":{"same":{"min_price":41}},"branch":{"same":{"min_price":89}}}}`, 200, "all")
	for _, id := range []string{"", "all", "absent"} {
		body := fmt.Sprintf(`{"stores":{"branch":{"same":{"min_price":999}},"%s":{"other":{"selected":true}}}}`, id)
		workspaceRequest(t, s, "POST", "targets/batch", body, 400, "all")
	}
	workspaceRequest(t, s, "POST", "targets/batch", `{"stores":{"branch":{"same":{"store_id":"default"}}}}`, 400, "all")
	for id, want := range map[string]int{"default": 41, "branch": 89} {
		targets, err := s.db.LoadStoreTargets(id)
		if err != nil || len(targets) != 1 || targets["same"].MinPrice != want {
			t.Fatalf("targets changed: %v %v", targets, err)
		}
	}
	s.eng.Log("private-default", "INFO", "default")
	s.eng.Log("private-branch", "INFO", "branch")
	raw = workspaceRequest(t, s, "GET", "logs/history?store_id=branch", "", 200)
	if strings.Contains(raw, "private-default") || !strings.Contains(raw, "private-branch") {
		t.Fatal(raw)
	}
	raw = workspaceRequest(t, s, "GET", "reprice/status", "", 200, "all")
	if !strings.Contains(raw, `"store_id":"all"`) {
		t.Fatal(raw)
	}
	workspaceRequest(t, s, "POST", "reprice/stop_all", "", 200, "all")
	workspaceRequest(t, s, "POST", "config", `{"authorization":"mock","interval_minutes":21}`, 200, "branch")
	workspaceRequest(t, s, "POST", "config?store_id=branch", `{"price_decrease_step":2}`, 200)
	st, err := s.db.GetStore("branch")
	if err != nil || st.Authorization != "mock" || st.IntervalMinutes != 21 || st.MinPriceRatio != 1.75 || st.PriceDecreaseStep != 2 {
		t.Fatalf("lost parameters %+v %v", st, err)
	}
	st, err = s.db.GetStore("default")
	global := s.cfgMgr.Get()
	if err != nil || st.Authorization != "" || st.IntervalMinutes != 11 || global.Authorization != "" || len(global.Targets) > 0 {
		t.Fatal("configuration escaped workspace")
	}
}

func TestFulfillmentRejectsForeignRecords(t *testing.T) {
	s := workspaceServer(t)
	for _, path := range []string{"fulfillment/shipments", "fulfillment/bookings"} {
		if got := workspaceRequest(t, s, "GET", path, "", 200, "default"); strings.TrimSpace(got) != "[]" {
			t.Fatal("reading an empty store created data", got)
		}
	}
	sh, err := s.db.CreateStoreShipment("branch", "SH-1", "draft", "JHB", "", []db.ShipmentItemRecord{{OrderID: 79, ShipQty: 4}})
	if err != nil {
		t.Fatal(err)
	}
	booking, err := s.db.CreateStoreBooking("branch", sh.ID, "JHB", "2026-12-31", "", "", "", "")
	if err != nil {
		t.Fatal(err)
	}
	list, err := s.db.GetStoreShipments("branch", "")
	if err != nil || len(list) != 1 || len(list[0].Items) != 1 {
		t.Fatalf("%v %v", list, err)
	}
	item := list[0].Items[0]
	for _, tc := range []struct {
		path, body string
		id         int64
	}{
		{"shipments/status", `{"id":%d,"status":"shipped"}`, sh.ID},
		{"shipments/item/update", `{"item_id":%d,"ship_qty":2}`, item.ID},
		{"bookings/create", `{"shipment_id":%d}`, sh.ID},
		{"bookings/status", `{"id":%d,"status":"completed"}`, booking.ID},
		{"bookings/delete", `{"id":%d}`, booking.ID},
		{"shipments/delete", `{"id":%d}`, sh.ID},
	} {
		workspaceRequest(t, s, "POST", "fulfillment/"+tc.path, fmt.Sprintf(tc.body, tc.id), 404, "default")
	}
	list, err = s.db.GetStoreShipments("branch", "draft")
	if err != nil || len(list) != 1 || len(list[0].Items) != 1 || list[0].Items[0].ShipQty != 4 {
		t.Fatalf("changed shipment %+v %v", list, err)
	}
	bookings, err := s.db.GetStoreBookings("branch")
	if err != nil || len(bookings) != 1 || bookings[0].Status != "scheduled" || bookings[0].ShipmentNo != sh.ShipmentNumber {
		t.Fatalf("changed booking %+v %v", bookings, err)
	}
	workspaceRequest(t, s, "POST", "fulfillment/shipments/status", fmt.Sprintf(`{"id":%d,"status":"confirmed"}`, sh.ID), 200, "branch")
	workspaceRequest(t, s, "POST", "fulfillment/bookings/delete", fmt.Sprintf(`{"id":%d}`, booking.ID), 200, "branch")
	workspaceRequest(t, s, "POST", "fulfillment/shipments/delete", fmt.Sprintf(`{"id":%d}`, sh.ID), 200, "branch")
}

func TestMergedWorkspaceOperations(t *testing.T) {
	s := workspaceServer(t)
	for _, op := range []string{"start_all", "pause_all", "stop_all"} {
		workspaceRequest(t, s, "POST", "reprice/"+op, "", 400)
		workspaceRequest(t, s, "POST", "reprice/"+op, "", 400, "branch")
	}
	workspaceRequest(t, s, "POST", "follow/preview", `{"items":[{"url":"PLID500"}]}`, 400, "branch")
	if s.clientPool.Get("branch") != nil {
		t.Fatal("preview opened a client without store authorization")
	}
	workspaceRequest(t, s, "POST", "targets", `{"123":{"selected":true,"min_price":80}}`, 200, "branch")
	for _, invalid := range []string{
		`{"selected":true,"min_price":0}`,
		`{"min_price":100,"max_price":20}`,
		`{"min_price":80,"store_id":"branch"}`,
	} {
		body := fmt.Sprintf(`{"stores":{"branch":{"123/7":{"min_price":90}},"default":{"123/7":%s}}}`, invalid)
		workspaceRequest(t, s, "POST", "targets/batch", body, 400, "all")
	}
	workspaceRequest(t, s, "POST", "targets/batch", `{"stores":{"branch":{"123":{"store_id":"default"},"123/7":{"min_price":90}}}}`, 400, "all")
	targets, err := s.db.LoadStoreTargets("branch")
	if err != nil || len(targets) != 1 || targets["123"].MinPrice != 80 || !targets["123"].Selected {
		t.Fatalf("partial changes after rejected batch: %+v %v", targets, err)
	}
	workspaceRequest(t, s, "POST", "targets/batch", `{"stores":{"branch":{"123/7":{"min_price":90}}}}`, 200, "all")
	targets, err = s.db.LoadStoreTargets("branch")
	if err != nil || len(targets) != 1 || targets["123/7"].MinPrice != 90 {
		t.Fatalf("legacy alias not replaced: %+v %v", targets, err)
	}
}

func TestRunningStoreConnectionCannotBeReplacedFromAnotherWindow(t *testing.T) {
	s := workspaceServer(t)
	workspaceRequest(t, s, "POST", "config", `{"authorization":"local"}`, 200, "branch")
	// There are no targets in the temporary database, so this worker never
	// accesses a seller. It remains running until explicitly stopped.
	workspaceRequest(t, s, "POST", "reprice/start", "", 200, "branch")
	defer s.eng.StopReprice("branch")
	workspaceRequest(t, s, "POST", "config", `{"authorization":"other","interval_minutes":7}`, 409, "branch")
	workspaceRequest(t, s, "PUT", "stores", `{"id":"branch","proxy_url":"test-proxy"}`, 409, "branch")
	workspaceRequest(t, s, "PUT", "stores", `{"id":"branch","name":"local alias"}`, 200, "branch")
	st, err := s.db.GetStore("branch")
	if err != nil || st.Authorization != "local" || st.ProxyURL != "" || st.IntervalMinutes != 11 || st.Name != "local alias" {
		t.Fatalf("connection changed: %+v %v", st, err)
	}
	workspaceRequest(t, s, "POST", "reprice/stop", "", 200, "branch")
	workspaceRequest(t, s, "POST", "config", `{"authorization":"other"}`, 200, "branch")
	if err := s.db.SetSellerName("branch", "local", "obsolete"); err == nil {
		t.Fatal("accepted previous seller name after credential change")
	}
}

func TestRepeatedPauseNeverResumesAnotherWindow(t *testing.T) {
	s := workspaceServer(t)
	for _, id := range []string{"default", "branch"} {
		if err := s.db.SaveStore(db.Store{ID: id, Name: id, Authorization: "fixture"}); err != nil {
			t.Fatal(err)
		}
		workspaceRequest(t, s, "POST", "reprice/start", "", 200, id)
		defer s.eng.StopReprice(id)
	}
	check := func(id string, paused bool) {
		t.Helper()
		if st := s.eng.GetStatus(id); !st.IsRunning || st.IsPaused != paused {
			t.Fatalf("store %s expected paused=%v got %+v", id, paused, st)
		}
	}
	for _, body := range []string{"", "", `{"paused":true}`} {
		workspaceRequest(t, s, "POST", "reprice/pause", body, 200, "branch")
		check("branch", true)
		check("default", false)
	}
	workspaceRequest(t, s, "POST", "reprice/start", "", 200, "branch")
	check("branch", true)
	for _, paused := range []string{"true", "true", "false", "false"} {
		workspaceRequest(t, s, "POST", "reprice/pause_all", `{"paused":`+paused+`}`, 200, "all")
		check("default", paused == "true")
		check("branch", paused == "true")
	}
	workspaceRequest(t, s, "POST", "reprice/pause", `{"paused":true}`, 200, "branch")
	workspaceRequest(t, s, "POST", "reprice/pause", `{"paused":"false"}`, 400, "branch")
	check("branch", true)
	workspaceRequest(t, s, "POST", "reprice/pause", `{"paused":false}`, 200, "branch")
	check("branch", false)
}

func TestStaleStoreEditPreservesProxy(t *testing.T) {
	s := workspaceServer(t)
	workspaceRequest(t, s, "PUT", "stores", `{"id":"branch","proxy_url":"http://127.0.0.1:23456"}`, 200, "branch")
	// A legacy full form and a modern conflicting edit must both be rejected.
	workspaceRequest(t, s, "PUT", "stores", `{"id":"branch","name":"Stale","proxy_url":"","interval_minutes":13}`, 409, "branch")
	workspaceRequest(t, s, "PUT", "stores", `{"id":"branch","proxy_url":"http://127.0.0.1:5555","expected_proxy":{"proxy_url":"","proxy_node_id":"","has_manual_proxy":false}}`, 409, "branch")
	workspaceRequest(t, s, "PUT", "stores", `{"id":"branch","proxy_node_id":"","expected_proxy":{"proxy_node_id":"","has_manual_proxy":false}}`, 409, "branch")
	workspaceRequest(t, s, "PUT", "stores", `{"id":"branch","name":"Renamed"}`, 200, "branch")
	store, err := s.db.GetStore("branch")
	if err != nil || store.Name != "Renamed" || store.IntervalMinutes != 11 || store.ProxyURL != "http://127.0.0.1:23456" {
		t.Fatalf("lost saved route: %+v %v", store, err)
	}
	workspaceRequest(t, s, "PUT", "stores", `{"id":"branch","proxy_url":"","expected_proxy":{"proxy_url":"http://127.0.0.1:23456","proxy_node_id":"","has_manual_proxy":true}}`, 200, "branch")
	if st, err := s.db.GetStore("branch"); err != nil || st.ProxyURL != "" {
		t.Fatal("explicit direct mode did not persist")
	}
}
