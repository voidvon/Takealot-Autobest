package server

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"strings"
	"testing"

	"takealot/pkg/antbrowser"
	"takealot/pkg/api"
	"takealot/pkg/db"
	"takealot/pkg/engine"
	"takealot/pkg/proxypool"
)

func TestProxyPoolAPIAndStoreAssignment(t *testing.T) {
	dir := t.TempDir()
	database, err := db.New(filepath.Join(dir, "stores.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer database.Close()

	pool := api.NewClientPool()
	eng := engine.NewEngine(nil, pool, database, nil)
	antMgr, err := antbrowser.NewManager(dir)
	if err != nil {
		t.Fatal(err)
	}
	defer antMgr.Close()
	ppMgr, err := proxypool.NewManager(dir)
	if err != nil {
		t.Fatal(err)
	}
	defer ppMgr.Close()
	antMgr.SetProxyResolver(ppMgr.ResolveStoreProxy, ppMgr.StoreProxyLabel)

	srv := NewServer(nil, pool, eng, database, nil, nil, nil, nil, "test")
	srv.SetAntBrowser(antMgr)
	srv.SetProxyPool(ppMgr)
	h := srv.Handler()

	// 1. Import pasted nodes into proxy pool.
	importBody := `{"name":"南非节点","content":"vless://11111111-1111-1111-1111-111111111111@za.example.com:443?security=tls&sni=za.example.com#ZA-01\nsocks5://u:supersecret@127.0.0.1:1080#ZA-02"}`
	req := httptest.NewRequest(http.MethodPost, "http://localhost/api/proxypool/subscriptions/import", strings.NewReader(importBody))
	w := httptest.NewRecorder()
	h.ServeHTTP(w, req)
	if w.Code != http.StatusOK {
		t.Fatalf("import failed: %d %s", w.Code, w.Body.String())
	}
	if strings.Contains(w.Body.String(), "supersecret") || strings.Contains(w.Body.String(), "11111111-1111-1111-1111-111111111111") {
		t.Fatalf("proxypool API response leaked proxy secrets: %s", w.Body.String())
	}

	var importResp struct {
		Success bool                     `json:"success"`
		Status  proxypool.StatusSnapshot `json:"status"`
	}
	if err := json.Unmarshal(w.Body.Bytes(), &importResp); err != nil {
		t.Fatal(err)
	}
	if len(importResp.Status.Nodes) != 2 {
		t.Fatalf("want 2 nodes, got %d", len(importResp.Status.Nodes))
	}
	nodeID := importResp.Status.Nodes[0].ID

	// 2. Create a store and assign the proxy pool node.
	created, err := database.CreateStore(db.Store{ID: "cape", Name: "Cape Store", IsActive: true})
	if err != nil {
		t.Fatal(err)
	}

	assignReq := httptest.NewRequest(http.MethodPut, "http://localhost/api/stores", strings.NewReader(`{"id":"cape","proxy_node_id":"`+nodeID+`"}`))
	assignReq.Header.Set("X-Store-Id", created.ID)
	assignW := httptest.NewRecorder()
	h.ServeHTTP(assignW, assignReq)
	if assignW.Code != http.StatusOK {
		t.Fatalf("assign proxy node failed: %d %s", assignW.Code, assignW.Body.String())
	}

	// 3. Assigning a non-existent node returns 400.
	badReq := httptest.NewRequest(http.MethodPut, "http://localhost/api/stores", strings.NewReader(`{"id":"cape","proxy_node_id":"node_does_not_exist"}`))
	badReq.Header.Set("X-Store-Id", created.ID)
	badW := httptest.NewRecorder()
	h.ServeHTTP(badW, badReq)
	if badW.Code != http.StatusBadRequest {
		t.Fatalf("expected 400 for invalid proxy node, got %d %s", badW.Code, badW.Body.String())
	}

	// 4. Management store list exposes proxy_node_id without exposing credentials.
	listReq := httptest.NewRequest(http.MethodGet, "http://localhost/api/stores", nil)
	listW := httptest.NewRecorder()
	h.ServeHTTP(listW, listReq)
	if listW.Code != http.StatusOK {
		t.Fatalf("list stores failed: %d", listW.Code)
	}
	if !strings.Contains(listW.Body.String(), nodeID) {
		t.Fatalf("store summary missing proxy_node_id: %s", listW.Body.String())
	}

	// 5. AntBrowser status reflects the assigned proxy pool node label.
	stReq := httptest.NewRequest(http.MethodGet, "http://localhost/api/antbrowser/status", nil)
	stW := httptest.NewRecorder()
	h.ServeHTTP(stW, stReq)
	if stW.Code != http.StatusOK {
		t.Fatalf("antbrowser status failed: %d", stW.Code)
	}
	var snap antbrowser.StatusSnapshot
	if err := json.Unmarshal(stW.Body.Bytes(), &snap); err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(snap.Stores["cape"].ProxyModeLabel, "ZA-01") {
		t.Fatalf("expected proxy label to contain ZA-01, got %q", snap.Stores["cape"].ProxyModeLabel)
	}
}
