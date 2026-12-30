package antbrowser

import (
	"context"
	"crypto/tls"
	"crypto/x509"
	"encoding/base64"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"path/filepath"
	"runtime"
	"testing"
)

func TestKernelChoiceAcrossRestarts(t *testing.T) {
	root := t.TempDir()
	dir := newKernelManager(root).chromeDir()
	for _, v := range []string{"148.0.9.1", "148.0.10.1"} {
		folder := filepath.Join(dir, kernelPrefix+v)
		name := "chrome"
		switch runtime.GOOS {
		case "darwin":
			folder = filepath.Join(folder, "Chromium.app", "Contents", "MacOS")
			name = "Chromium"
		case "windows":
			name = "chrome.exe"
		}
		if err := os.MkdirAll(folder, 0700); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(filepath.Join(folder, name), nil, 0700); err != nil {
			t.Fatal(err)
		}
	}
	if got := newKernelManager(root).Status("").Version; got != "148.0.10.1" {
		t.Fatal(got)
	}
	for _, tc := range []struct{ current, want string }{
		{"148.0.9.1", "148.0.9.1"}, {"missing", "148.0.10.1"},
	} {
		if err := os.WriteFile(filepath.Join(dir, ".current"), []byte(kernelPrefix+tc.current), 0600); err != nil {
			t.Fatal(err)
		}
		k := newKernelManager(root)
		if _, got := k.FindExecutable(""); got != tc.want {
			t.Fatal(got)
		}
		if _, got := k.FindExecutable(filepath.Join(dir, kernelPrefix+"148.0.10.1")); got != "148.0.10.1" {
			t.Fatal(got)
		}
	}
}

func TestUnknownMacBundle(t *testing.T) {
	if runtime.GOOS != "darwin" {
		t.Skip("macOS bundles")
	}
	root := t.TempDir()
	bundle := filepath.Join(root, "Incomplete.app")
	if err := os.Mkdir(bundle, 0700); err != nil {
		t.Fatal(err)
	}
	for _, path := range []string{bundle, root} {
		if _, ok := findChromiumBinary(path); ok {
			t.Fatal(path)
		}
	}
}

func TestHTTPSProxyConnect(t *testing.T) {
	for raw, want := range map[string]string{
		"https://example.test": "example.test:443",
		"http://[::1]":         "[::1]:80",
		"https://[::1]:1234":   "[::1]:1234",
		"socks5://localhost":   "localhost:1080",
	} {
		u, err := url.Parse(raw)
		if err != nil || upstreamAddress(u) != want {
			t.Fatal(raw)
		}
	}
	srv := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.TLS == nil || r.Method != "CONNECT" || r.Host != "example.test:443" || r.Header.Get("Proxy-Authorization") != "Basic "+base64.StdEncoding.EncodeToString([]byte("test:only")) {
			t.Error("expected authenticated TLS CONNECT")
			w.WriteHeader(400)
			return
		}
		w.Header().Set("Content-Length", "0")
		w.WriteHeader(200)
	}))
	defer srv.Close()
	u, _ := url.Parse(srv.URL)
	u.User = url.UserPassword("test", "only")
	roots := x509.NewCertPool()
	roots.AddCert(srv.Certificate())
	b := proxyBridge{upstream: u, tlsConfig: &tls.Config{RootCAs: roots}}
	conn, err := b.dialUpstreamTarget(context.Background(), "example.test:443")
	if err != nil {
		t.Fatal(err)
	}
	conn.Close()
	b.tlsConfig = &tls.Config{RootCAs: roots, ServerName: "different.example"}
	if conn, err = b.dialUpstreamTarget(context.Background(), "example.test:443"); err == nil {
		conn.Close()
		t.Fatal("accepted wrong certificate name")
	}
}
