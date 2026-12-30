package main

import (
	"context"
	"encoding/json"
	"errors"
	"net/url"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"slices"
	"strings"
	"testing"

	"takealot/pkg/antbrowser"
	"takealot/pkg/browsersession"
	"takealot/pkg/db"
)

func TestSaveLogExport(t *testing.T) {
	path := filepath.Join(t.TempDir(), "运行日志.txt")
	content := "[2026-10-22T16:59:45+08:00] [WARN] [店铺: Huihengxin / store-1] 前台报价访问被拒绝\r\n"
	saved, err := saveLogExport(content, func() (string, error) { return path, nil })
	if err != nil || saved != path {
		t.Fatalf("save export: path=%q error=%v", saved, err)
	}
	raw, err := os.ReadFile(path)
	if err != nil || string(raw) != "\xef\xbb\xbf"+content {
		t.Fatalf("UTF-8 log content changed: %q, %v", raw, err)
	}
	if saved, err := saveLogExport(content, func() (string, error) { return "", nil }); err != nil || saved != "" {
		t.Fatalf("cancelling the dialog should not report a saved file: %q, %v", saved, err)
	}
	for _, tc := range []struct {
		name   string
		choose func() (string, error)
		want   string
	}{
		{"dialog failed", func() (string, error) { return "", errors.New("dialog failed") }, "选择日志保存位置失败"},
		{"write failed", func() (string, error) { return t.TempDir(), nil }, "保存日志失败"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			if saved, err := saveLogExport(content, tc.choose); err == nil || saved != "" || !strings.Contains(err.Error(), tc.want) {
				t.Fatalf("export error was lost: %q, %v", saved, err)
			}
		})
	}
}

func TestStoreWorkspaceURL(t *testing.T) {
	const local = "http://127.0.0.1:19376"
	for _, id := range []string{"shop-a", "旧店/分组?#%", "x/../../test"} {
		u, err := url.Parse(storeWorkspaceURL(local, id))
		if err != nil || u.Scheme+"://"+u.Host != local || u.Path != "/" || u.RawQuery != "" {
			t.Fatalf("invalid local workspace URL for %q: %v %v", id, u, err)
		}
		parts := strings.Split(u.EscapedFragment(), "/")
		if len(parts) != 4 || parts[1] != "stores" || parts[3] != "dashboard" {
			t.Fatalf("unexpected workspace route: %v", parts)
		}
		if got, err := url.PathUnescape(parts[2]); err != nil || got != id {
			t.Fatalf("wrong store %q for %q", got, id)
		}
	}
}

func buildFakeAppChromium(t *testing.T, argsFile string) string {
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
	raw, _ := json.Marshal(os.Args[1:])
	_ = os.WriteFile(` + "`" + argsFile + "`" + `, raw, 0600)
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

func TestOpenStoreWorkspaceLaunchesDedicatedEmbeddedInstance(t *testing.T) {
	tmp := t.TempDir()
	argsFile := filepath.Join(tmp, "args.json")
	fakeChrome := buildFakeAppChromium(t, argsFile)

	database, err := db.New(filepath.Join(tmp, "app.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer database.Close()
	if _, err := database.CreateStore(db.Store{ID: "shop-a", Name: "Shop A"}); err != nil {
		t.Fatal(err)
	}
	antMgr, err := antbrowser.NewManager(tmp)
	if err != nil {
		t.Fatal(err)
	}
	defer antMgr.Close()
	if _, err := antMgr.UpdateConfig(antbrowser.ConfigPatch{ChromePath: &fakeChrome}); err != nil {
		t.Fatal(err)
	}
	sessions, err := browsersession.New(filepath.Join(tmp, "sessions"), browsersession.NewNativeDriver(), nil)
	if err != nil {
		t.Fatal(err)
	}
	app := &App{
		ctx:             context.Background(),
		localURL:        "http://127.0.0.1:19376",
		database:        database,
		browserSessions: sessions,
		antBrowser:      antMgr,
	}
	if err := app.OpenStoreWorkspace("shop-a"); err != nil {
		t.Fatalf("OpenStoreWorkspace failed: %v", err)
	}
	raw, err := os.ReadFile(argsFile)
	if err != nil {
		t.Fatalf("read args file: %v", err)
	}
	var launchedArgs []string
	if err := json.Unmarshal(raw, &launchedArgs); err != nil {
		t.Fatal(err)
	}
	if !slices.Contains(launchedArgs, "http://127.0.0.1:19376/#/stores/shop-a/dashboard") || !slices.Contains(launchedArgs, antbrowser.DefaultSellerURL) {
		t.Fatalf("missing startup URLs in launched args: %+v", launchedArgs)
	}
	stored, err := database.GetStore("shop-a")
	if err != nil || stored.AntProfileID != antbrowser.EmbeddedProfileID("shop-a") {
		t.Fatalf("store binding not persisted: %+v %v", stored, err)
	}
}
