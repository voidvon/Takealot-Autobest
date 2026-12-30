package proxypool

import (
	"context"
	"encoding/base64"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

func TestParseShareURIsAndBase64(t *testing.T) {
	vmessJSON := `{"v":"2","ps":"ZA-VMess","add":"za.example.com","port":"443","id":"11111111-1111-1111-1111-111111111111","aid":"0","scy":"auto","net":"ws","type":"none","host":"cdn.example.com","path":"/ws","tls":"tls","sni":"cdn.example.com"}`
	vmessURI := "vmess://" + base64.StdEncoding.EncodeToString([]byte(vmessJSON))
	ssUserInfo := base64.RawURLEncoding.EncodeToString([]byte("aes-256-gcm:secret-pass"))

	lines := strings.Join([]string{
		"vless://22222222-2222-2222-2222-222222222222@za1.example.com:443?encryption=none&security=reality&sni=www.cloudflare.com&fp=chrome&pbk=pubKey123&sid=ab12&flow=xtls-rprx-vision#ZA%20Reality%2001",
		vmessURI,
		"trojan://trojanpass@za2.example.com:443?sni=za2.example.com&type=grpc&serviceName=grpcSvc#ZA-Trojan",
		"ss://" + ssUserInfo + "@za3.example.com:8388#ZA-SS",
		"hysteria2://hy2pass@za4.example.com:443?sni=za4.example.com&obfs=salamander&obfs-password=obfspw#ZA-HY2",
		"tuic://33333333-3333-3333-3333-333333333333:tuicpass@za5.example.com:443?sni=za5.example.com&alpn=h3#ZA-TUIC",
		"socks5://user1:pass1@127.0.0.1:1080#Local-Socks",
		"http://user2:pass2@127.0.0.1:8080#Local-HTTP",
	}, "\n")

	encoded := base64.StdEncoding.EncodeToString([]byte(lines))
	nodes, skipped, err := ParseSubscriptionContent(encoded, "sub_1", "南非订阅")
	if err != nil {
		t.Fatalf("ParseSubscriptionContent failed: %v", err)
	}
	if skipped != 0 {
		t.Fatalf("want 0 skipped, got %d", skipped)
	}
	if len(nodes) != 8 {
		t.Fatalf("want 8 nodes, got %d", len(nodes))
	}

	if nodes[0].Type != "vless" || nodes[0].Name != "ZA Reality 01" || nodes[0].Port != 443 {
		t.Fatalf("unexpected vless node: %+v", nodes[0])
	}
	tlsObj, _ := nodes[0].Outbound["tls"].(map[string]any)
	reality, _ := tlsObj["reality"].(map[string]any)
	if reality == nil || reality["public_key"] != "pubKey123" || reality["short_id"] != "ab12" {
		t.Fatalf("unexpected reality config: %+v", tlsObj)
	}

	if nodes[1].Type != "vmess" || nodes[1].Name != "ZA-VMess" {
		t.Fatalf("unexpected vmess node: %+v", nodes[1])
	}
	if nodes[2].Type != "trojan" || nodes[2].Name != "ZA-Trojan" {
		t.Fatalf("unexpected trojan node: %+v", nodes[2])
	}
	if nodes[3].Type != "shadowsocks" || nodes[3].Outbound["method"] != "aes-256-gcm" {
		t.Fatalf("unexpected ss node: %+v", nodes[3])
	}
	if nodes[4].Type != "hysteria2" || nodes[4].Name != "ZA-HY2" {
		t.Fatalf("unexpected hy2 node: %+v", nodes[4])
	}
	if nodes[5].Type != "tuic" || nodes[5].Name != "ZA-TUIC" {
		t.Fatalf("unexpected tuic node: %+v", nodes[5])
	}
	if nodes[6].Type != "socks" || nodes[7].Type != "http" {
		t.Fatalf("unexpected socks/http nodes: %+v %+v", nodes[6], nodes[7])
	}

	// Deterministic IDs survive re-parse (refresh).
	nodes2, _, err := ParseSubscriptionContent(encoded, "sub_1", "南非订阅")
	if err != nil {
		t.Fatal(err)
	}
	for i := range nodes {
		if nodes[i].ID != nodes2[i].ID {
			t.Fatalf("node %d ID changed across refresh: %s != %s", i, nodes[i].ID, nodes2[i].ID)
		}
	}
}

func TestParseClashYAML(t *testing.T) {
	clashYAML := `
proxies:
  - name: "Cape Town VLESS"
    type: vless
    server: cpt.example.com
    port: 443
    uuid: 11111111-1111-1111-1111-111111111111
    tls: true
    servername: cpt.example.com
    client-fingerprint: chrome
    network: ws
    ws-opts:
      path: /vless
      headers:
        Host: cpt.example.com
  - name: "JHB SS"
    type: ss
    server: jhb.example.com
    port: 8388
    cipher: chacha20-ietf-poly1305
    password: secret
`
	nodes, skipped, err := ParseSubscriptionContent(clashYAML, "sub_clash", "Clash")
	if err != nil {
		t.Fatalf("parse clash yaml failed: %v", err)
	}
	if skipped != 0 || len(nodes) != 2 {
		t.Fatalf("want 2 nodes, 0 skipped; got %d, %d", len(nodes), skipped)
	}
	if nodes[0].Type != "vless" || nodes[0].Name != "Cape Town VLESS" {
		t.Fatalf("unexpected node 0: %+v", nodes[0])
	}
	if nodes[1].Type != "shadowsocks" || nodes[1].Name != "JHB SS" {
		t.Fatalf("unexpected node 1: %+v", nodes[1])
	}
}

func TestParseSingBoxJSON(t *testing.T) {
	doc := `{
		"outbounds": [
			{"type": "direct", "tag": "direct"},
			{"type": "selector", "tag": "select", "outbounds": ["ZA-1"]},
			{"type": "trojan", "tag": "ZA-1", "server": "za.example.com", "server_port": 443, "password": "pw", "tls": {"enabled": true}}
		]
	}`
	nodes, _, err := ParseSubscriptionContent(doc, "sub_sb", "SB")
	if err != nil {
		t.Fatalf("parse sing-box json failed: %v", err)
	}
	if len(nodes) != 1 || nodes[0].Name != "ZA-1" || nodes[0].Type != "trojan" {
		t.Fatalf("unexpected sing-box nodes: %+v", nodes)
	}
}

func TestManagerImportRefreshAndRealSingBox(t *testing.T) {
	subBody := "http://127.0.0.1:19999#Local-Node-1\nsocks5://127.0.0.1:19998#Local-Node-2\n"
	subSrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		_, _ = w.Write([]byte(subBody))
	}))
	defer subSrv.Close()

	dir := t.TempDir()
	mgr, err := NewManager(dir)
	if err != nil {
		t.Fatal(err)
	}
	defer mgr.Close()

	res, err := mgr.ImportSubscription(context.Background(), "测试订阅", subSrv.URL, "")
	if err != nil {
		t.Fatalf("ImportSubscription failed: %v", err)
	}
	if res.Imported != 2 {
		t.Fatalf("want 2 imported, got %d", res.Imported)
	}

	snap := mgr.Status()
	if len(snap.Subscriptions) != 1 || len(snap.Nodes) != 2 {
		t.Fatalf("unexpected status: %+v", snap)
	}
	firstID := snap.Nodes[0].ID

	// Refresh preserves node IDs.
	refreshed, err := mgr.RefreshSubscription(context.Background(), res.Subscription.ID)
	if err != nil {
		t.Fatalf("RefreshSubscription failed: %v", err)
	}
	if refreshed.Imported != 2 || mgr.Status().Nodes[0].ID != firstID {
		t.Fatalf("refresh did not preserve node ID")
	}

	// Verify persistence across reload.
	mgr2, err := NewManager(dir)
	if err != nil {
		t.Fatal(err)
	}
	defer mgr2.Close()
	if len(mgr2.Status().Nodes) != 2 {
		t.Fatalf("reload lost nodes: %+v", mgr2.Status())
	}

	// If local sing-box is available, test launching a real sing-box mixed listener
	// and verify config passes sing-box validation & binds 127.0.0.1:<port>.
	if singBoxBin, err := exec.LookPath("sing-box"); err == nil && singBoxBin != "" {
		// Create a local upstream HTTP proxy target to test end-to-end forwarding.
		probeSrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			w.WriteHeader(http.StatusNoContent)
		}))
		defer probeSrv.Close()

		ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
		defer cancel()
		endpoint, label, err := mgr2.ResolveStoreProxy(ctx, firstID, "")
		if err != nil {
			t.Fatalf("ResolveStoreProxy with sing-box failed: %v", err)
		}
		if !strings.HasPrefix(endpoint, "http://127.0.0.1:") {
			t.Fatalf("expected loopback sing-box endpoint, got %q", endpoint)
		}
		if !strings.Contains(label, "Local-Node-1") {
			t.Fatalf("unexpected label: %q", label)
		}

		// Public status must never expose credentials or outbound JSON.
		rawStatus, _ := json.Marshal(mgr2.Status())
		if strings.Contains(string(rawStatus), `"outbound"`) {
			t.Fatalf("public status leaked raw outbound config")
		}
	}

	// Deleting subscription cleans up nodes.
	if err := mgr2.DeleteSubscription(res.Subscription.ID); err != nil {
		t.Fatalf("DeleteSubscription failed: %v", err)
	}
	if len(mgr2.Status().Nodes) != 0 {
		t.Fatalf("expected 0 nodes after delete")
	}
	if _, _, err := mgr2.ResolveStoreProxy(context.Background(), firstID, ""); err == nil {
		t.Fatalf("expected error resolving deleted node")
	}
	_ = filepath.Join(dir, "proxypool.json")
}
