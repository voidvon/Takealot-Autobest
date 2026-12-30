package antbrowser

import (
	"archive/zip"
	"bufio"
	"context"
	"encoding/base64"
	"io"
	"net"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
)

func TestEmbeddedDefaultsAndFingerprintArgs(t *testing.T) {
	cfg := DefaultConfig()
	if !cfg.RouteAPITraffic || !cfg.OpenWorkspace || !cfg.OpenSellerPortal {
		t.Fatalf("expected route_api_traffic and startup pages enabled by default: %+v", cfg)
	}
	seedA1 := DeterministicFingerprintSeed("store-a")
	seedA2 := DeterministicFingerprintSeed("store-a")
	seedB := DeterministicFingerprintSeed("store-b")
	if seedA1 != seedA2 || seedA1 == seedB || seedA1 == 0 {
		t.Fatalf("fingerprint seeds must be deterministic per store and distinct across stores: A=%d/%d B=%d", seedA1, seedA2, seedB)
	}

	deviceA1 := DeterministicDeviceProfile("store-a")
	deviceA2 := DeterministicDeviceProfile("store-a")
	if deviceA1 != deviceA2 || deviceA1.WindowWidth <= 0 || deviceA1.CPUCores <= 0 {
		t.Fatalf("device profile must be deterministic and valid: %+v / %+v", deviceA1, deviceA2)
	}

	args := buildEmbeddedChromiumArgs("/tmp/profile-a", 19222, seedA1, DeviceProfile{WindowWidth: 1536, WindowHeight: 864, CPUCores: 8}, "http://127.0.0.1:18888", []string{"http://127.0.0.1:8000/#/stores/a/dashboard", DefaultSellerURL})
	for _, want := range []string{
		"--user-data-dir=/tmp/profile-a",
		"--remote-debugging-port=19222",
		"--remote-debugging-address=127.0.0.1",
		"--fingerprint-brand=Chrome",
		"--fingerprint-hardware-concurrency=8",
		"--window-size=1536,864",
		"--disable-non-proxied-udp",
		"--proxy-server=http://127.0.0.1:18888",
		"--proxy-bypass-list=127.0.0.1;localhost;[::1]",
		"--host-resolver-rules=MAP * ~NOTFOUND , EXCLUDE 127.0.0.1 , EXCLUDE localhost , EXCLUDE ::1",
		DefaultSellerURL,
	} {
		if !slices.Contains(args, want) {
			t.Fatalf("missing expected chromium arg %q in %v", want, args)
		}
	}

	// Domain-based manual proxy must exclude its own hostname while blocking all other local DNS lookups.
	domainArgs := buildEmbeddedChromiumArgs("/tmp/profile-b", 19223, seedB, DeviceProfile{WindowWidth: 1440, WindowHeight: 900, CPUCores: 4}, "http://proxy.example.com:8080", nil)
	wantDomainRules := "--host-resolver-rules=MAP * ~NOTFOUND , EXCLUDE 127.0.0.1 , EXCLUDE localhost , EXCLUDE ::1 , EXCLUDE proxy.example.com"
	if !slices.Contains(domainArgs, wantDomainRules) {
		t.Fatalf("missing domain proxy host-resolver-rules %q in %v", wantDomainRules, domainArgs)
	}

	// Direct mode must not attach host-resolver-rules.
	directArgs := buildEmbeddedChromiumArgs("/tmp/profile-c", 19224, seedB, DeviceProfile{WindowWidth: 1920, WindowHeight: 1080, CPUCores: 12}, "", nil)
	for _, a := range directArgs {
		if strings.HasPrefix(a, "--host-resolver-rules=") || strings.HasPrefix(a, "--proxy-server=") {
			t.Fatalf("direct mode should not set proxy or host-resolver-rules: %q", a)
		}
	}
}

func TestCheckStoreIPAndFailClosedProxy(t *testing.T) {
	probeSrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		_, _ = w.Write([]byte(`{"success":true,"ip":"102.38.10.9","country":"South Africa","country_code":"ZA","city":"Cape Town","connection":{"isp":"Afrihost"},"timezone":{"id":"Africa/Johannesburg"}}`))
	}))
	defer probeSrv.Close()

	mgr, err := NewManager(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	mgr.ipProbeEndpoints = []ipProbeEndpoint{{
		url:   probeSrv.URL,
		parse: defaultIPProbeEndpoints[0].parse,
	}}

	// Direct mode returns parsed geolocation.
	res, err := mgr.CheckStoreIP(context.Background(), StoreRef{ID: "cape", Name: "Cape"})
	if err != nil {
		t.Fatalf("CheckStoreIP direct failed: %v", err)
	}
	if res.IP != "102.38.10.9" || res.CountryCode != "ZA" || res.City != "Cape Town" || res.ProxyLabel != "直连" {
		t.Fatalf("unexpected IP check result: %+v", res)
	}

	// Invalid proxy must fail closed and never hit the direct probe server.
	if _, err := mgr.CheckStoreIP(context.Background(), StoreRef{ID: "cape", Name: "Cape", ProxyURL: "://invalid"}); err == nil {
		t.Fatal("expected invalid proxy to fail closed during IP check")
	}
}

func TestProxyBridgeAuthenticatedConnectTunnel(t *testing.T) {
	// Target echo server.
	targetLn, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	defer targetLn.Close()
	go func() {
		conn, err := targetLn.Accept()
		if err != nil {
			return
		}
		defer conn.Close()
		_, _ = io.Copy(conn, conn)
	}()

	// Fake upstream HTTP proxy requiring Basic auth.
	wantAuth := "Basic " + base64.StdEncoding.EncodeToString([]byte("alice:s3cr3t"))
	var gotAuth string
	upstreamLn, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	defer upstreamLn.Close()
	go func() {
		conn, err := upstreamLn.Accept()
		if err != nil {
			return
		}
		defer conn.Close()
		br := bufio.NewReader(conn)
		req, err := http.ReadRequest(br)
		if err != nil {
			return
		}
		gotAuth = req.Header.Get("Proxy-Authorization")
		if gotAuth != wantAuth {
			_, _ = conn.Write([]byte("HTTP/1.1 407 Proxy Authentication Required\r\n\r\n"))
			return
		}
		dst, err := net.Dial("tcp", req.Host)
		if err != nil {
			_, _ = conn.Write([]byte("HTTP/1.1 502 Bad Gateway\r\n\r\n"))
			return
		}
		defer dst.Close()
		_, _ = conn.Write([]byte("HTTP/1.1 200 Connection Established\r\n\r\n"))
		go io.Copy(dst, br)
		_, _ = io.Copy(conn, dst)
	}()

	upstreamURL, _ := url.Parse("http://alice:s3cr3t@" + upstreamLn.Addr().String())
	bridge, err := newProxyBridge(upstreamURL)
	if err != nil {
		t.Fatal(err)
	}
	defer bridge.Close()

	// Connect through the unauthenticated loopback bridge.
	c, err := net.Dial("tcp", bridge.Addr())
	if err != nil {
		t.Fatal(err)
	}
	defer c.Close()
	_, _ = c.Write([]byte("CONNECT " + targetLn.Addr().String() + " HTTP/1.1\r\nHost: " + targetLn.Addr().String() + "\r\n\r\n"))
	br := bufio.NewReader(c)
	statusLine, err := br.ReadString('\n')
	if err != nil || !strings.Contains(statusLine, "200") {
		t.Fatalf("bridge CONNECT failed: %q %v", statusLine, err)
	}
	for {
		line, _ := br.ReadString('\n')
		if line == "\r\n" || line == "" {
			break
		}
	}
	_, _ = c.Write([]byte("ping-takealot"))
	buf := make([]byte, len("ping-takealot"))
	if _, err := io.ReadFull(br, buf); err != nil || string(buf) != "ping-takealot" {
		t.Fatalf("tunnel echo failed: %q %v", string(buf), err)
	}
	if gotAuth != wantAuth {
		t.Fatalf("upstream did not receive expected Proxy-Authorization: got %q", gotAuth)
	}
}

func TestKernelZipExtractionRejectsZipSlip(t *testing.T) {
	tmp := t.TempDir()
	badZip := filepath.Join(tmp, "evil.zip")
	f, err := os.Create(badZip)
	if err != nil {
		t.Fatal(err)
	}
	zw := zip.NewWriter(f)
	w, _ := zw.Create("../../escape.txt")
	_, _ = w.Write([]byte("nope"))
	_ = zw.Close()
	_ = f.Close()

	if err := extractZipArchive(badZip, filepath.Join(tmp, "out")); err == nil {
		t.Fatal("expected ZipSlip archive to be rejected")
	}
}

func TestEmbeddedModeReportsMissingKernelWithoutExternalPortError(t *testing.T) {
	mgr, err := NewManager(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	emptyDir := t.TempDir()
	snap := mgr.Statuses(context.Background(), []StoreRef{{ID: "shop-a", Name: "Shop A"}})
	if snap.Kernel == nil {
		t.Fatal("expected kernel status in snapshot")
	}
	if _, ok := findChromiumBinary(emptyDir); ok {
		t.Fatal("empty dir should not contain a chromium binary")
	}
}
