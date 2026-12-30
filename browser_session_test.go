package main

import (
	"context"
	"encoding/json"
	"net/http"
	"path/filepath"
	"strings"
	"testing"

	"takealot/pkg/antbrowser"
	"takealot/pkg/browsersession"
	"takealot/pkg/db"
	"takealot/pkg/engine"
)

type sessionDriver struct {
	browsersession.Driver
	proxies []string
}

func (d *sessionDriver) Start() error { return nil }
func (d *sessionDriver) Create(_, _, proxy, _, _ string) error {
	d.proxies = append(d.proxies, proxy)
	return nil
}
func (d *sessionDriver) Destroy(string) error { return nil }
func (d *sessionDriver) Close()               {}
func (d *sessionDriver) Eval(_ context.Context, _ string, script string) (string, error) {
	body := `{"count":1}`
	if strings.Contains(script, "https://api.takealot.com") {
		body = `{"buybox":{}}`
	}
	raw, err := json.Marshal(map[string]any{"status": 200, "body": body})
	return string(raw), err
}

func TestNativeSessionKeepsResolvedPoolProxy(t *testing.T) {
	root := t.TempDir()
	d, err := db.New(filepath.Join(root, "test.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer d.Close()
	if _, err = d.CreateStore(db.Store{ID: "shop", Name: "Shop", ProxyNodeID: "pool"}); err != nil {
		t.Fatal(err)
	}
	m, err := antbrowser.NewManager(root)
	if err != nil {
		t.Fatal(err)
	}
	defer m.Close()
	off := false
	if _, err = m.UpdateConfig(antbrowser.ConfigPatch{RouteAPITraffic: &off}); err != nil {
		t.Fatal(err)
	}
	const endpoint = "http://127.0.0.1:18990"
	m.SetProxyResolver(func(_ context.Context, id, _ string) (string, string, error) {
		if id != "pool" {
			t.Fatal(id)
		}
		return endpoint, "pool", nil
	}, nil)
	driver := &sessionDriver{}
	native, err := browsersession.New(root, driver, m.NativeVerification)
	if err != nil {
		t.Fatal(err)
	}
	defer native.Close()
	if err = native.Start(); err != nil {
		t.Fatal(err)
	}
	app := &App{ctx: context.Background(), antBrowser: m, browserSessions: native, database: d, engine: engine.NewEngine(nil, nil, d, nil)}
	tr := antbrowser.NewTransport(m, func(id string) (antbrowser.StoreRef, error) {
		return antbrowser.StoreRef{ID: id, ProxyNodeID: "pool"}, nil
	}, nil, app.engine.SetVerificationRequired, native.Do)
	if err = app.ConfigureBrowserSession("shop", true); err != nil {
		t.Fatal(err)
	}
	if err = app.CheckBrowserSession("shop"); err != nil {
		t.Fatal(err)
	}
	req, _ := http.NewRequest("GET", "https://seller-api.takealot.com/v2/offers/count", nil)
	resp, err := tr.Do("shop", "", req, nil)
	if err != nil {
		t.Fatal(err)
	}
	resp.Body.Close()
	if len(driver.proxies) != 2 || driver.proxies[0] != endpoint || driver.proxies[1] != endpoint || app.engine.GetStatus("shop").IsPaused {
		t.Fatalf("wrong native session: %v", driver.proxies)
	}
}
