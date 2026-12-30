package server

import (
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"testing"

	"takealot/pkg/antbrowser"
	"takealot/pkg/api"
	"takealot/pkg/db"
	"takealot/pkg/engine"
)

func buildFakeChromiumBinary(t *testing.T) string {
	t.Helper()
	srcDir := t.TempDir()
	srcPath := filepath.Join(srcDir, "main.go")
	src := `package main
import (
	"encoding/json"
	"net/http"
	"os"
	"os/signal"
	"strings"
	"syscall"
)
func main() {
	var port string
	for _, a := range os.Args[1:] {
		if v, ok := strings.CutPrefix(a, "--remote-debugging-port="); ok {
			port = v
		}
	}
	mux := http.NewServeMux()
	mux.HandleFunc("/json/version", func(w http.ResponseWriter, r *http.Request) {
		_ = json.NewEncoder(w).Encode(map[string]string{
			"webSocketDebuggerUrl": "ws://127.0.0.1:" + port + "/devtools/browser/fake",
		})
	})
	srv := &http.Server{Addr: "127.0.0.1:" + port, Handler: mux}
	go srv.ListenAndServe()
	ch := make(chan os.Signal, 1)
	signal.Notify(ch, syscall.SIGTERM, syscall.SIGINT)
	<-ch
	_ = srv.Close()
}
`
	if err := os.WriteFile(srcPath, []byte(src), 0600); err != nil {
		t.Fatal(err)
	}
	binName := "chrome"
	if runtime.GOOS == "windows" {
		binName = "chrome.exe"
	}
	outPath := filepath.Join(srcDir, binName)
	cmd := exec.Command("go", "build", "-o", outPath, srcPath)
	if out, err := cmd.CombinedOutput(); err != nil {
		t.Fatalf("build fake chromium: %v\n%s", err, string(out))
	}
	return outPath
}

func TestAntBrowserServerEndpoints(t *testing.T) {
	fakeChrome := buildFakeChromiumBinary(t)
	tmp := t.TempDir()
	d, err := db.New(filepath.Join(tmp, "test.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer d.Close()
	if _, err := d.CreateStore(db.Store{ID: "shop-a", Name: "Shop A"}); err != nil {
		t.Fatal(err)
	}
	if _, err := d.CreateStore(db.Store{ID: "shop-b", Name: "Shop B", ProxyURL: "http://127.0.0.1:7890"}); err != nil {
		t.Fatal(err)
	}

	antMgr, err := antbrowser.NewManager(tmp)
	if err != nil {
		t.Fatal(err)
	}
	defer antMgr.Close()
	pool := api.NewClientPool()
	eng := engine.NewEngine(nil, pool, d, nil)
	srv := NewServer(nil, pool, eng, d, nil, nil, nil, nil, "test")
	srv.SetAntBrowser(antMgr)
	srv.SetLocalURL("http://127.0.0.1:18080")
	h := srv.Handler()

	do := func(method, path, body, storeID string, wantCode int) string {
		t.Helper()
		req := httptest.NewRequest(method, "http://localhost"+path, strings.NewReader(body))
		if storeID != "" {
			req.Header.Set("X-Store-Id", storeID)
		}
		w := httptest.NewRecorder()
		h.ServeHTTP(w, req)
		if w.Code != wantCode {
			t.Fatalf("%s %s (store=%s): want %d, got %d: %s", method, path, storeID, wantCode, w.Code, w.Body.String())
		}
		return w.Body.String()
	}

	// Reject removed external mode fields under DisallowUnknownFields.
	do(http.MethodPut, "/api/antbrowser/config", `{"mode":"external","base_url":"http://127.0.0.1:19876"}`, "", http.StatusBadRequest)
	// Reject invalid seller URL.
	do(http.MethodPut, "/api/antbrowser/config", `{"seller_url":"not-a-url"}`, "", http.StatusBadRequest)
	// Kernel status endpoint is available.
	do(http.MethodGet, "/api/antbrowser/kernel", "", "", http.StatusOK)
	// Configure fake embedded chromium kernel and verify route_api_traffic defaults to true.
	cfgRaw := do(http.MethodPut, "/api/antbrowser/config", fmt.Sprintf(`{"chrome_path":%q}`, fakeChrome), "", http.StatusOK)
	if !strings.Contains(cfgRaw, `"route_api_traffic":true`) {
		t.Fatalf("expected route_api_traffic=true by default: %s", cfgRaw)
	}
	// Single-store launch and verify reject missing or "all" store id.
	do(http.MethodPost, "/api/antbrowser/launch", `{}`, "", http.StatusBadRequest)
	do(http.MethodPost, "/api/antbrowser/launch", `{}`, "all", http.StatusBadRequest)
	do(http.MethodPost, "/api/antbrowser/verify", `{}`, "all", http.StatusBadRequest)

	// Launch separate embedded instances for shop-a and shop-b.
	rawA := do(http.MethodPost, "/api/antbrowser/launch", `{}`, "shop-a", http.StatusOK)
	rawB := do(http.MethodPost, "/api/antbrowser/launch", `{"target":"seller"}`, "shop-b", http.StatusOK)
	var respA, respB struct {
		Result antbrowser.LaunchResult `json:"result"`
	}
	_ = json.Unmarshal([]byte(rawA), &respA)
	_ = json.Unmarshal([]byte(rawB), &respB)
	if respA.Result.ProfileID == "" || respB.Result.ProfileID == "" || respA.Result.ProfileID == respB.Result.ProfileID {
		t.Fatalf("expected distinct embedded instances, got A=%+v B=%+v", respA.Result, respB.Result)
	}

	// Status reports both running and never leaks store proxy credentials.
	rawStatus := do(http.MethodGet, "/api/antbrowser/status", "", "", http.StatusOK)
	if strings.Contains(rawStatus, "7890") {
		t.Fatalf("status leaked raw proxy url: %s", rawStatus)
	}
	var snap antbrowser.StatusSnapshot
	if err := json.Unmarshal([]byte(rawStatus), &snap); err != nil || !snap.Connected || !snap.Stores["shop-a"].Running || !snap.Stores["shop-b"].Running {
		t.Fatalf("unexpected status snapshot: %+v %v", snap, err)
	}

	// Stop shop-a leaves shop-b running.
	do(http.MethodPost, "/api/antbrowser/stop", `{}`, "shop-a", http.StatusOK)
	rawStatus = do(http.MethodGet, "/api/antbrowser/status", "", "", http.StatusOK)
	_ = json.Unmarshal([]byte(rawStatus), &snap)
	if snap.Stores["shop-a"].Running || !snap.Stores["shop-b"].Running {
		t.Fatalf("expected shop-a stopped and shop-b running: %+v", snap.Stores)
	}
}
