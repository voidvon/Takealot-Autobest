package main

import (
	"context"
	"fmt"
	"net/url"
	"os"
	"takealot/pkg/account"
	"takealot/pkg/browsersession"
	"takealot/pkg/db"
	"takealot/pkg/engine"
	"time"

	wailsruntime "github.com/wailsapp/wails/v2/pkg/runtime"
)

// App struct manages desktop window lifecycle
type App struct {
	ctx             context.Context
	localURL        string
	browserSessions *browsersession.Manager
	database        *db.DB
	engine          *engine.Engine
	account         *account.Manager
}

// NewApp creates a new App application struct
func NewApp() *App {
	return &App{}
}

// startup is called when the app starts. The context is saved
// so we can call the runtime methods
func (a *App) startup(ctx context.Context) {
	a.ctx = ctx
}

// shutdown is called at application termination
func (a *App) shutdown(ctx context.Context) {
	if a.engine != nil {
		a.engine.StopAll()
	}
	if a.browserSessions != nil {
		a.browserSessions.Close()
	}
}

// OpenStoreWorkspace opens only this instance's local console. The desktop
// caller supplies a store ID, never a destination URL or seller credentials.
func (a *App) OpenStoreWorkspace(storeID string) error {
	if a.localURL == "" || storeID == "" || storeID == "all" {
		return fmt.Errorf("请选择有效的店铺")
	}
	store, err := a.browserStore(storeID)
	if err != nil {
		return err
	}
	wailsruntime.BrowserOpenURL(a.ctx, storeWorkspaceURL(a.localURL, store.ID))
	return nil
}

func storeWorkspaceURL(localURL, storeID string) string {
	return localURL + "/#/stores/" + url.PathEscape(storeID) + "/dashboard"
}

// ExportLogs opens a native save dialog because embedded webviews do not
// consistently support downloads from blob URLs.
func (a *App) ExportLogs(content string) (string, error) {
	if a.ctx == nil {
		return "", fmt.Errorf("桌面应用尚未就绪")
	}
	return saveLogExport(content, func() (string, error) {
		return wailsruntime.SaveFileDialog(a.ctx, wailsruntime.SaveDialogOptions{
			Title:                "导出运行日志",
			DefaultFilename:      "takealot-logs-" + time.Now().Format("20060102-150405") + ".txt",
			Filters:              []wailsruntime.FileFilter{{DisplayName: "文本日志 (*.txt)", Pattern: "*.txt"}},
			CanCreateDirectories: true,
		})
	})
}

func saveLogExport(content string, choosePath func() (string, error)) (string, error) {
	path, err := choosePath()
	if err != nil {
		return "", fmt.Errorf("选择日志保存位置失败: %w", err)
	}
	if path == "" {
		return "", nil // The user cancelled the dialog.
	}
	// UTF-8 BOM keeps Chinese logs readable in Windows text editors.
	if err := os.WriteFile(path, []byte("\xef\xbb\xbf"+content), 0600); err != nil {
		return "", fmt.Errorf("保存日志失败: %w", err)
	}
	return path, nil
}
