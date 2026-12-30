package main

import (
	"context"
	"fmt"
	"log"
	"takealot/pkg/account"
	"takealot/pkg/antbrowser"
	"takealot/pkg/browsersession"
	"takealot/pkg/db"
	"takealot/pkg/engine"
	"time"
)

func (a *App) configureBrowserSessions(root string, database *db.DB, eng *engine.Engine, accountMgr *account.Manager) error {
	manager, err := browsersession.New(root, browsersession.NewNativeDriver(), a.antBrowser.NativeVerification)
	if err != nil {
		return err
	}
	a.browserSessions = manager
	a.database = database
	a.engine = eng
	a.account = accountMgr
	return nil
}
func (a *App) domReady(ctx context.Context) {
	if a.browserSessions != nil {
		if err := a.browserSessions.Start(); err != nil {
			log.Printf("内嵌访问会话不可用: %v", err)
		}
	}
}
func (a *App) browserStore(storeID string) (*db.Store, error) {
	if a.ctx == nil || a.browserSessions == nil || a.database == nil {
		return nil, fmt.Errorf("访问会话需要桌面版")
	}
	if a.account != nil && !a.account.IsValid() {
		return nil, fmt.Errorf("请登录并开通有效 VIP")
	}
	store, err := a.database.GetStore(storeID)
	if err != nil || store == nil {
		return nil, fmt.Errorf("店铺不存在")
	}
	return store, nil
}

// These bindings exist only on the local Wails application view. The embedded
// Takealot views are created without bindings or the application's URL handler.
func (a *App) BrowserSessionStatuses() []browsersession.Status {
	statuses := []browsersession.Status{}
	if a.browserSessions == nil || a.database == nil {
		return statuses
	}
	if a.account != nil && !a.account.IsValid() {
		return statuses
	}
	stores, err := a.database.GetStores()
	if err != nil {
		return statuses
	}
	for _, store := range stores {
		statuses = append(statuses, a.browserSessions.Status(store.ID))
	}
	return statuses
}

// Resolve the same endpoint used by Transport.Do before touching the native
// profile. Disabling the session must remain possible even for a deleted node.
func (a *App) sessionProxy(store *db.Store) (string, error) {
	if a.antBrowser == nil {
		if store.ProxyNodeID != "" {
			return "", fmt.Errorf("代理池服务未就绪")
		}
		return store.ProxyURL, nil
	}
	ctx, cancel := context.WithTimeout(a.ctx, 15*time.Second)
	defer cancel()
	return a.antBrowser.ResolveStoreProxy(ctx, antbrowser.StoreRef{
		ID: store.ID, ProxyNodeID: store.ProxyNodeID, ProxyURL: store.ProxyURL,
	})
}

func (a *App) ConfigureBrowserSession(storeID string, enabled bool) error {
	store, err := a.browserStore(storeID)
	if err != nil {
		return err
	}
	status := a.engine.GetStatus(storeID)
	if status.IsRunning || status.FollowRunning {
		return fmt.Errorf("请先停止该店铺任务，再切换请求方式")
	}
	if !enabled {
		return a.browserSessions.Configure(storeID, "", false)
	}
	proxy, err := a.sessionProxy(store)
	if err != nil {
		return err
	}
	return a.browserSessions.Configure(storeID, proxy, true)
}
func (a *App) ShowBrowserSession(storeID, origin string, bounds browsersession.Bounds) error {
	store, err := a.browserStore(storeID)
	if err != nil {
		return err
	}
	if !a.browserSessions.Status(storeID).Enabled {
		return fmt.Errorf("请先启用持久会话")
	}
	proxy, err := a.sessionProxy(store)
	if err != nil {
		return err
	}
	return a.browserSessions.Show(storeID, proxy, origin, bounds)
}
func (a *App) HideBrowserSession() error {
	if a.browserSessions == nil {
		return nil
	}
	return a.browserSessions.Hide()
}
func (a *App) ShowBrowserSessionPanels(storeID string, sellerBounds, publicBounds browsersession.Bounds) error {
	store, err := a.browserStore(storeID)
	if err != nil {
		return err
	}
	if !a.browserSessions.Status(storeID).Enabled {
		return fmt.Errorf("请先启用持久会话")
	}
	proxy, err := a.sessionProxy(store)
	if err != nil {
		return err
	}
	return a.browserSessions.ShowPanels(storeID, proxy, sellerBounds, publicBounds)
}
func (a *App) ReloadBrowserSession(storeID, origin string) error {
	store, err := a.browserStore(storeID)
	if err != nil {
		return err
	}
	if !a.browserSessions.Status(storeID).Enabled {
		return fmt.Errorf("请先启用持久会话")
	}
	proxy, err := a.sessionProxy(store)
	if err != nil {
		return err
	}
	return a.browserSessions.Reload(storeID, proxy, origin)
}
func (a *App) CheckBrowserSession(storeID string) error {
	store, err := a.browserStore(storeID)
	if err != nil {
		return err
	}
	if !a.browserSessions.Status(storeID).Enabled {
		return fmt.Errorf("请先启用持久会话")
	}
	proxy, err := a.sessionProxy(store)
	if err != nil {
		return err
	}
	ctx, cancel := context.WithTimeout(a.ctx, 65*time.Second)
	defer cancel()
	return a.browserSessions.Check(ctx, storeID, proxy, store.Authorization)
}
