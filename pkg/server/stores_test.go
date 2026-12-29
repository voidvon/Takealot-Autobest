package server

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"strings"
	"testing"

	"takealot/pkg/api"
	"takealot/pkg/db"
	"takealot/pkg/engine"
)

func TestStoreManagement(t *testing.T) {
	d, err := db.New(filepath.Join(t.TempDir(), "stores.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer d.Close()
	pool := api.NewClientPool()
	eng := engine.NewEngine(nil, pool, d, nil)
	h := NewServer(nil, pool, eng, d, nil, nil, nil, nil, "test").Handler()

	call := func(method, path, body, id string, code int) string {
		t.Helper()
		r := httptest.NewRequest(method, "http://localhost/api/stores"+path, strings.NewReader(body))
		if id != "" {
			r.Header.Set("X-Store-Id", id)
		}
		w := httptest.NewRecorder()
		h.ServeHTTP(w, r)
		if w.Code != code {
			t.Fatalf("%s %s: want %d, got %d %s", method, path, code, w.Code, w.Body.String())
		}
		if path == "" {
			for _, private := range []string{"authorization", "proxy_url", "test-secret", "proxy-secret", "interval_minutes", "min_price_ratio", "active_store_id"} {
				if strings.Contains(w.Body.String(), private) {
					t.Fatalf("management response included %s", private)
				}
			}
		}
		return w.Body.String()
	}
	list := func() []managedStore {
		t.Helper()
		var result struct {
			Stores []managedStore `json:"stores"`
		}
		if err := json.Unmarshal([]byte(call("GET", "", "", "", 200)), &result); err != nil || result.Stores == nil {
			t.Fatal("list must be an array", err)
		}
		return result.Stores
	}
	if len(list()) != 0 {
		t.Fatal("not empty")
	}
	call("POST", "", `{"name":"   "}`, "", 400)
	call("POST", "", `{"name":"A","id":"all"}`, "", 400)
	call("POST", "", `{"name":"  Cape Home  ","group":" 家居 ","id":"cape","authorization":"test-secret","seller_name":"API name","proxy_url":"proxy-secret","interval_minutes":31}`, "", 200)
	call("POST", "", `{"name":"cape home"}`, "", http.StatusConflict)
	call("POST", "", `{"name":"overwrite","id":"cape"}`, "", http.StatusConflict)
	call("POST", "", `{"name":"New"}`, "", 200)
	rows := list()
	if len(rows) != 2 || rows[0].ID == "" || rows[0].Name != "New" || rows[0].APIConfigured || rows[0].Status.IsRunning ||
		rows[1].Name != "Cape Home" || rows[1].Group != "家居" || !rows[1].APIConfigured || rows[1].Status.IsRunning {
		t.Fatalf("unexpected records: %+v", rows)
	}
	if pool.Get("cape") != nil || pool.Get(rows[0].ID) != nil {
		t.Fatal("listing/creating should not initialize API clients")
	}
	for _, id := range []string{"", "all"} {
		call("GET", "/detail", "", id, 400)
		call("POST", "/sync", "", id, 400)
	}
	call("GET", "/detail", "", "missing", 404)
	call("POST", "/sync", "", "missing", 404)
	call("POST", "/sync", "", rows[0].ID, 400)
	call("PUT", "", `{"id":"missing","name":"oops"}`, "missing", 404)
	call("PUT", "", `{"id":"cape","name":"oops"}`, rows[0].ID, 400)
	call("PUT", "", `{"id":"cape","group":123}`, "cape", 400)
	call("DELETE", "?id=cape", "", "all", 400)
	call("DELETE", "?id=missing", "", "missing", 404)
	if stored, err := d.GetStore("cape"); err != nil || stored.SellerName != "API name" || stored.Name != "Cape Home" {
		t.Fatalf("creation lost seller name or alias: %+v %v", stored, err)
	}
	if err := d.SetSellerName("cape", "test-secret", "Official"); err != nil {
		t.Fatal(err)
	}
	call("PUT", "", `{"id":"cape","group":"更新","is_active":false}`, "cape", 200)
	var result struct {
		Store db.Store `json:"store"`
	}
	if err := json.Unmarshal([]byte(call("GET", "/detail", "", "cape", 200)), &result); err != nil {
		t.Fatal(err)
	}
	st := result.Store
	if st.Name != "Cape Home" || st.SellerName != "Official" || st.Authorization != "test-secret" || st.ProxyURL != "proxy-secret" ||
		st.IntervalMinutes != 31 || st.Group != "更新" || st.IsActive {
		t.Fatalf("partial edit lost config: %+v", st)
	}
	if len(list()) != 2 {
		t.Fatal("unexpected additional store")
	}
}
