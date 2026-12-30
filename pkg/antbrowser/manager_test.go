package antbrowser

import (
	"context"
	"encoding/json"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
)

// buildFakeChromium compiles a tiny cross-platform Go executable that mimics
// Chromium's --remote-debugging-port HTTP /json/version endpoint and records
// its launch arguments to a JSON file inside its --user-data-dir.
func buildFakeChromium(t *testing.T) string {
	t.Helper()
	srcDir := t.TempDir()
	srcPath := filepath.Join(srcDir, "main.go")
	src := `package main
import (
	"encoding/json"
	"net/http"
	"os"
	"os/signal"
	"path/filepath"
	"strings"
	"syscall"
)
func main() {
	var port, userDir string
	for _, a := range os.Args[1:] {
		if v, ok := strings.CutPrefix(a, "--remote-debugging-port="); ok {
			port = v
		}
		if v, ok := strings.CutPrefix(a, "--user-data-dir="); ok {
			userDir = v
		}
	}
	if userDir != "" {
		raw, _ := json.Marshal(os.Args[1:])
		_ = os.WriteFile(filepath.Join(userDir, "launched-args.json"), raw, 0600)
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

func TestManagerOneInstancePerStoreIsolation(t *testing.T) {
	fakeBin := buildFakeChromium(t)
	dir := t.TempDir()
	mgr, err := NewManager(dir)
	if err != nil {
		t.Fatal(err)
	}
	defer mgr.Close()

	pub, err := mgr.UpdateConfig(ConfigPatch{ChromePath: &fakeBin})
	if err != nil || pub.ChromePath != fakeBin || !pub.RouteAPITraffic {
		t.Fatalf("update config failed: %+v %v", pub, err)
	}
	// Reload from disk to verify persistence.
	reloaded, err := NewManager(dir)
	if err != nil {
		t.Fatal(err)
	}
	defer reloaded.Close()

	if res := reloaded.TestConnection(context.Background(), nil); !res.OK || !res.Connected {
		t.Fatalf("expected embedded kernel ready: %+v", res)
	}

	stores := []StoreRef{
		{ID: "store-a", Name: "Shop A", Group: "Home", ProxyURL: "socks5://127.0.0.1:1080"},
		{ID: "store-b", Name: "Shop B", Group: "Tech"},
	}
	bindings := map[string][2]string{}
	saveBinding := func(storeID, profileID, launchCode string) error {
		bindings[storeID] = [2]string{profileID, launchCode}
		for i := range stores {
			if stores[i].ID == storeID {
				stores[i].AntProfileID = profileID
				stores[i].AntLaunchCode = launchCode
			}
		}
		return nil
	}

	resA, err := reloaded.LaunchStore(context.Background(), stores[0], "http://127.0.0.1:18080", "default", saveBinding)
	if err != nil || !resA.Created || resA.ProfileID == "" || resA.DebugPort <= 0 {
		t.Fatalf("launch store A failed: %+v %v", resA, err)
	}
	resB, err := reloaded.LaunchStore(context.Background(), stores[1], "http://127.0.0.1:18080", "default", saveBinding)
	if err != nil || !resB.Created || resB.ProfileID == "" || resB.DebugPort <= 0 {
		t.Fatalf("launch store B failed: %+v %v", resB, err)
	}
	if resA.ProfileID == resB.ProfileID || resA.DebugPort == resB.DebugPort {
		t.Fatalf("stores must not share profile or CDP port: A=%+v B=%+v", resA, resB)
	}

	// Verify distinct args, proxy, and fingerprint seeds were passed to Chromium.
	readArgs := func(storeID string) []string {
		raw, err := os.ReadFile(filepath.Join(reloaded.embedded.profileDir(storeID), "launched-args.json"))
		if err != nil {
			t.Fatalf("read launched args for %s: %v", storeID, err)
		}
		var args []string
		if err := json.Unmarshal(raw, &args); err != nil {
			t.Fatal(err)
		}
		return args
	}
	argsA := strings.Join(readArgs("store-a"), " ")
	argsB := strings.Join(readArgs("store-b"), " ")
	if !strings.Contains(argsA, "--proxy-server=socks5://127.0.0.1:1080") {
		t.Fatalf("store A missing proxy arg: %s", argsA)
	}
	if strings.Contains(argsB, "--proxy-server=") {
		t.Fatalf("store B without proxy should not set --proxy-server: %s", argsB)
	}
	if !strings.Contains(argsA, "--fingerprint=") || !strings.Contains(argsB, "--fingerprint=") {
		t.Fatalf("missing fingerprint args: A=%s B=%s", argsA, argsB)
	}

	// Launching store A again must reuse its running instance.
	resA2, err := reloaded.LaunchStore(context.Background(), stores[0], "http://127.0.0.1:18080", "seller", saveBinding)
	if err != nil || resA2.Created || resA2.ProfileID != resA.ProfileID || resA2.DebugPort != resA.DebugPort {
		t.Fatalf("second launch should reuse running instance: %+v %v", resA2, err)
	}
	if len(resA2.StartURLs) != 1 || resA2.StartURLs[0] != DefaultSellerURL {
		t.Fatalf("unexpected seller-only start URLs: %+v", resA2.StartURLs)
	}

	snap := reloaded.Statuses(context.Background(), stores)
	if !snap.Connected || !snap.Stores["store-a"].Running || !snap.Stores["store-b"].Running {
		t.Fatalf("expected both store instances running: %+v", snap)
	}

	if err := reloaded.StopStore(context.Background(), stores[0]); err != nil {
		t.Fatalf("stop store A failed: %v", err)
	}
	snap = reloaded.Statuses(context.Background(), stores)
	if snap.Stores["store-a"].Running || !snap.Stores["store-b"].Running {
		t.Fatalf("stopping store A must not affect store B: %+v", snap.Stores)
	}
}
