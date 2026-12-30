package antbrowser

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"net/url"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync"

	"takealot/pkg/localstate"
)

const (
	DefaultSellerURL = "https://sellers.takealot.com"
	DefaultCheckURL  = "https://browserleaks.com/ip"
	DirectProxyID    = "__direct__"
	DirectProxyURL   = "direct://"
)

type Config struct {
	ChromePath       string `json:"chrome_path"`
	OpenWorkspace    bool   `json:"open_workspace"`
	OpenSellerPortal bool   `json:"open_seller_portal"`
	SellerURL        string `json:"seller_url"`
	RouteAPITraffic  bool   `json:"route_api_traffic"`
}

type PublicConfig struct {
	ChromePath       string `json:"chrome_path"`
	OpenWorkspace    bool   `json:"open_workspace"`
	OpenSellerPortal bool   `json:"open_seller_portal"`
	SellerURL        string `json:"seller_url"`
	RouteAPITraffic  bool   `json:"route_api_traffic"`
}

type ConfigPatch struct {
	ChromePath       *string `json:"chrome_path"`
	OpenWorkspace    *bool   `json:"open_workspace"`
	OpenSellerPortal *bool   `json:"open_seller_portal"`
	SellerURL        *string `json:"seller_url"`
	RouteAPITraffic  *bool   `json:"route_api_traffic"`
}

func DefaultConfig() Config {
	return Config{
		OpenWorkspace:    true,
		OpenSellerPortal: true,
		SellerURL:        DefaultSellerURL,
		RouteAPITraffic:  true,
	}
}

func (c Config) Public() PublicConfig {
	return PublicConfig{
		ChromePath:       strings.TrimSpace(c.ChromePath),
		OpenWorkspace:    c.OpenWorkspace,
		OpenSellerPortal: c.OpenSellerPortal,
		SellerURL:        firstNonEmpty(c.SellerURL, DefaultSellerURL),
		RouteAPITraffic:  c.RouteAPITraffic,
	}
}

func ValidateSellerURL(raw string) (string, error) {
	trimmed := strings.TrimSpace(raw)
	if trimmed == "" {
		return DefaultSellerURL, nil
	}
	u, err := url.Parse(trimmed)
	if err != nil || (u.Scheme != "http" && u.Scheme != "https") || u.Host == "" {
		return "", errors.New("卖家后台地址必须是有效的 http(s) 链接")
	}
	return u.String(), nil
}

// StoreRef carries the store fields needed to maintain a strict 1:1 fingerprint
// browser instance mapping without importing pkg/db.
type StoreRef struct {
	ID            string
	Name          string
	Group         string
	ProxyURL      string
	ProxyNodeID   string
	AntProfileID  string
	AntLaunchCode string
}

type ProxyResolverFunc func(ctx context.Context, proxyNodeID, manualProxyURL string) (resolvedURL string, label string, err error)
type ProxyLabelerFunc func(proxyNodeID, manualProxyURL string) string

type StoreStatus struct {
	StoreID             string `json:"store_id"`
	ProfileID           string `json:"profile_id,omitempty"`
	ProfileName         string `json:"profile_name,omitempty"`
	LaunchCode          string `json:"launch_code,omitempty"`
	Bound               bool   `json:"bound"`
	Running             bool   `json:"running"`
	DebugPort           int    `json:"debug_port,omitempty"`
	DebugReady          bool   `json:"debug_ready,omitempty"`
	Pid                 int    `json:"pid,omitempty"`
	ProxyModeLabel      string `json:"proxy_mode_label,omitempty"`
	DeviceSummary       string `json:"device_summary,omitempty"`
	LastError           string `json:"last_error,omitempty"`
	NeedsVerification   bool   `json:"needs_verification,omitempty"`
	VerificationMessage string `json:"verification_message,omitempty"`
}

type StatusSnapshot struct {
	Connected       bool                   `json:"connected"`
	RouteAPITraffic bool                   `json:"route_api_traffic"`
	Kernel          *KernelStatus          `json:"kernel,omitempty"`
	Error           string                 `json:"error,omitempty"`
	Stores          map[string]StoreStatus `json:"stores"`
}

type RuntimeSessionInfo struct {
	StoreID     string
	ProfileID   string
	ProfileName string
	LaunchCode  string
	DebugPort   int
	CDPBaseURL  string
}

type LaunchResult struct {
	StoreID     string   `json:"store_id"`
	ProfileID   string   `json:"profile_id"`
	ProfileName string   `json:"profile_name"`
	LaunchCode  string   `json:"launch_code"`
	Created     bool     `json:"created"`
	Running     bool     `json:"running"`
	DebugPort   int      `json:"debug_port,omitempty"`
	DebugReady  bool     `json:"debug_ready,omitempty"`
	CDPURL      string   `json:"cdp_url,omitempty"`
	StartURLs   []string `json:"start_urls"`
}

type TestResult struct {
	OK        bool   `json:"ok"`
	Connected bool   `json:"connected"`
	Message   string `json:"message"`
}

type BindCallback func(storeID, profileID, launchCode string) error

type Manager struct {
	mu               sync.Mutex
	configPath       string
	config           Config
	locksMu          sync.Mutex
	storeLocks       map[string]*sync.Mutex
	kernel           *kernelManager
	embedded         *embeddedRuntime
	proxyResolver    ProxyResolverFunc
	proxyLabeler     ProxyLabelerFunc
	ipProbeEndpoints []ipProbeEndpoint
	verification     verificationRouter
}

func NewManager(dataRoot string) (*Manager, error) {
	m := &Manager{
		configPath: filepath.Join(dataRoot, "antbrowser.json"),
		config:     DefaultConfig(),
		storeLocks: make(map[string]*sync.Mutex),
		kernel:     newKernelManager(dataRoot),
		embedded:   newEmbeddedRuntime(dataRoot),
	}
	if dataRoot == "" {
		return m, nil
	}
	raw, err := os.ReadFile(m.configPath)
	if os.IsNotExist(err) {
		return m, nil
	}
	if err != nil {
		return nil, fmt.Errorf("读取指纹浏览器配置失败: %w", err)
	}
	loaded := DefaultConfig()
	if err := json.Unmarshal(raw, &loaded); err != nil {
		return nil, fmt.Errorf("解析指纹浏览器配置失败: %w", err)
	}
	loaded.ChromePath = strings.TrimSpace(loaded.ChromePath)
	if sellerURL, err := ValidateSellerURL(loaded.SellerURL); err == nil {
		loaded.SellerURL = sellerURL
	} else {
		loaded.SellerURL = DefaultSellerURL
	}
	m.config = loaded
	return m, nil
}

func (m *Manager) KernelStatus() KernelStatus {
	return m.kernel.Status(m.Config().ChromePath)
}

func (m *Manager) DownloadKernel(useProxy bool, customURL string) error {
	return m.kernel.StartDownload(useProxy, customURL)
}

func (m *Manager) Close() {
	if m != nil && m.embedded != nil {
		m.embedded.CloseAll()
	}
}

func (m *Manager) SetProxyResolver(resolver ProxyResolverFunc, labeler ProxyLabelerFunc) {
	if m == nil {
		return
	}
	m.mu.Lock()
	m.proxyResolver = resolver
	m.proxyLabeler = labeler
	m.mu.Unlock()
}

func (m *Manager) ResolveStoreProxy(ctx context.Context, store StoreRef) (string, error) {
	resolved, err := m.resolveStoreForLaunch(ctx, store)
	if err != nil {
		return "", err
	}
	return strings.TrimSpace(resolved.ProxyURL), nil
}

func (m *Manager) resolveStoreForLaunch(ctx context.Context, store StoreRef) (StoreRef, error) {
	store.ProxyNodeID = strings.TrimSpace(store.ProxyNodeID)
	store.ProxyURL = strings.TrimSpace(store.ProxyURL)
	hasNode := store.ProxyNodeID != "" && store.ProxyNodeID != DirectProxyID
	if strings.EqualFold(store.ProxyURL, DirectProxyURL) || store.ProxyURL == DirectProxyID {
		store.ProxyURL = ""
	}
	m.mu.Lock()
	resolver := m.proxyResolver
	m.mu.Unlock()
	if resolver == nil {
		if hasNode {
			return store, errors.New("代理池服务未就绪，无法解析所选代理节点")
		}
		return store, nil
	}
	resolvedURL, _, err := resolver(ctx, store.ProxyNodeID, store.ProxyURL)
	if err != nil {
		return store, err
	}
	resolvedURL = strings.TrimSpace(resolvedURL)
	if (hasNode || store.ProxyURL != "") && (resolvedURL == "" || resolvedURL == DirectProxyID || strings.EqualFold(resolvedURL, DirectProxyURL)) {
		return store, errors.New("代理节点未返回有效出口地址（已阻止直连防关联）")
	}
	store.ProxyURL = resolvedURL
	return store, nil
}

func (m *Manager) lockStore(storeID string) *sync.Mutex {
	m.locksMu.Lock()
	defer m.locksMu.Unlock()
	lock, ok := m.storeLocks[storeID]
	if !ok {
		lock = &sync.Mutex{}
		m.storeLocks[storeID] = lock
	}
	return lock
}

func (m *Manager) Config() Config {
	m.mu.Lock()
	defer m.mu.Unlock()
	return m.config
}

func (m *Manager) PublicConfig() PublicConfig {
	return m.Config().Public()
}

func (m *Manager) UpdateConfig(patch ConfigPatch) (PublicConfig, error) {
	m.verification.mu.Lock()
	defer m.verification.mu.Unlock()
	updated, changed, err := m.updateConfig(patch)
	if changed {
		m.verification.switchLocked(updated.RouteAPITraffic)
	}
	return updated, err
}

func (m *Manager) updateConfig(patch ConfigPatch) (PublicConfig, bool, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	next := m.config
	if patch.ChromePath != nil {
		next.ChromePath = strings.TrimSpace(*patch.ChromePath)
	}
	if patch.OpenWorkspace != nil {
		next.OpenWorkspace = *patch.OpenWorkspace
	}
	if patch.OpenSellerPortal != nil {
		next.OpenSellerPortal = *patch.OpenSellerPortal
	}
	if patch.SellerURL != nil {
		sellerURL, err := ValidateSellerURL(*patch.SellerURL)
		if err != nil {
			return m.config.Public(), false, err
		}
		next.SellerURL = sellerURL
	}
	if patch.RouteAPITraffic != nil {
		next.RouteAPITraffic = *patch.RouteAPITraffic
	}
	if !next.OpenWorkspace && !next.OpenSellerPortal {
		return m.config.Public(), false, errors.New("请至少选择一个启动打开页面（本地工作台或卖家后台）")
	}
	if m.configPath != "" {
		raw, err := json.MarshalIndent(next, "", "  ")
		if err != nil {
			return m.config.Public(), false, err
		}
		if err := localstate.WriteFile(m.configPath, raw, 0600); err != nil {
			return m.config.Public(), false, fmt.Errorf("保存指纹浏览器配置失败: %w", err)
		}
	}
	changed := m.config.RouteAPITraffic != next.RouteAPITraffic
	m.config = next
	return next.Public(), changed, nil
}

func (m *Manager) TestConnection(_ context.Context, override *ConfigPatch) TestResult {
	cfg := m.Config()
	if override != nil && override.ChromePath != nil {
		cfg.ChromePath = strings.TrimSpace(*override.ChromePath)
	}
	execPath, ver := m.kernel.FindExecutable(cfg.ChromePath)
	if execPath == "" {
		return TestResult{
			OK:        false,
			Connected: false,
			Message:   "尚未检测到内置指纹浏览器内核，请点击「一键下载内核」自动安装",
		}
	}
	label := "内置 Fingerprint Chromium 内核已就绪"
	if ver != "" {
		label += " (" + ver + ")"
	}
	return TestResult{
		OK:        true,
		Connected: true,
		Message:   label,
	}
}

func StoreHash(storeID string) string {
	sum := sha256.Sum256([]byte(storeID))
	return hex.EncodeToString(sum[:])
}

func StoreWorkspaceURL(localURL, storeID string) string {
	base := strings.TrimRight(strings.TrimSpace(localURL), "/")
	if base == "" || strings.TrimSpace(storeID) == "" {
		return ""
	}
	return base + "/#/stores/" + url.PathEscape(storeID) + "/dashboard"
}

// Statuses returns the current embedded kernel status and every store's
// isolated browser instance status.
func (m *Manager) Statuses(_ context.Context, stores []StoreRef) StatusSnapshot {
	m.mu.Lock()
	cfg := m.config
	labeler := m.proxyLabeler
	m.mu.Unlock()
	kernelStatus := m.kernel.Status(cfg.ChromePath)
	snap := m.embedded.snapshot(stores, kernelStatus, labeler)
	snap.RouteAPITraffic = cfg.RouteAPITraffic
	return snap
}

// LaunchStore starts (or opens tabs in) the store's dedicated 1:1 fingerprint
// browser instance with the configured startup URLs and store proxy.
func (m *Manager) LaunchStore(ctx context.Context, store StoreRef, localURL, target string, saveBinding BindCallback) (*LaunchResult, error) {
	if strings.TrimSpace(store.ID) == "" || store.ID == "all" {
		return nil, errors.New("请选择有效的店铺")
	}
	lock := m.lockStore(store.ID)
	lock.Lock()
	defer lock.Unlock()

	cfg := m.Config()
	startURLs, err := buildStartURLs(cfg, localURL, store.ID, target)
	if err != nil {
		return nil, err
	}
	resolvedStore, err := m.resolveStoreForLaunch(ctx, store)
	if err != nil {
		return nil, err
	}
	chromePath, _ := m.kernel.FindExecutable(cfg.ChromePath)
	return m.embedded.startOrReuse(ctx, chromePath, resolvedStore, startURLs, false, true, saveBinding)
}

func (m *Manager) StopStore(_ context.Context, store StoreRef) error {
	if strings.TrimSpace(store.ID) == "" || store.ID == "all" {
		return errors.New("请选择有效的店铺")
	}
	lock := m.lockStore(store.ID)
	lock.Lock()
	defer lock.Unlock()

	return m.embedded.stop(store.ID)
}

// EnsureRuntimeSession starts (or reuses) the store's dedicated 1:1 fingerprint
// browser instance and waits until its per-instance Chromium DevTools port is ready.
func (m *Manager) EnsureRuntimeSession(ctx context.Context, store StoreRef, forceRestart bool, saveBinding BindCallback) (*RuntimeSessionInfo, error) {
	if strings.TrimSpace(store.ID) == "" || store.ID == "all" {
		return nil, errors.New("请选择有效的店铺")
	}
	lock := m.lockStore(store.ID)
	lock.Lock()
	defer lock.Unlock()

	resolvedStore, err := m.resolveStoreForLaunch(ctx, store)
	if err != nil {
		return nil, err
	}
	return m.startRuntimeLocked(ctx, resolvedStore, forceRestart, saveBinding)
}

// The caller holds the store lock and has already resolved the proxy.
func (m *Manager) startRuntimeLocked(ctx context.Context, store StoreRef, forceRestart bool, saveBinding BindCallback) (*RuntimeSessionInfo, error) {
	cfg := m.Config()
	chromePath, _ := m.kernel.FindExecutable(cfg.ChromePath)
	res, err := m.embedded.startOrReuse(ctx, chromePath, store, nil, forceRestart, false, saveBinding)
	if err != nil {
		return nil, err
	}
	return &RuntimeSessionInfo{
		StoreID:     store.ID,
		ProfileID:   res.ProfileID,
		ProfileName: res.ProfileName,
		LaunchCode:  res.LaunchCode,
		DebugPort:   res.DebugPort,
		CDPBaseURL:  res.CDPURL,
	}, nil
}

func buildStartURLs(cfg Config, localURL, storeID, target string) ([]string, error) {
	workspaceURL := StoreWorkspaceURL(localURL, storeID)
	sellerURL := firstNonEmpty(cfg.SellerURL, DefaultSellerURL)
	urls := make([]string, 0, 2)
	add := func(u string) {
		if u != "" && !slices.Contains(urls, u) {
			urls = append(urls, u)
		}
	}
	switch strings.ToLower(strings.TrimSpace(target)) {
	case "workspace":
		if workspaceURL == "" {
			return nil, errors.New("本地工作台地址尚未就绪")
		}
		add(workspaceURL)
	case "seller":
		add(sellerURL)
	case "check":
		add(DefaultCheckURL)
	case "both":
		add(workspaceURL)
		add(sellerURL)
	case "", "default":
		if cfg.OpenWorkspace {
			add(workspaceURL)
		}
		if cfg.OpenSellerPortal {
			add(sellerURL)
		}
		if len(urls) == 0 {
			add(sellerURL)
			add(workspaceURL)
		}
	default:
		return nil, errors.New("不支持的启动页面模式")
	}
	return urls, nil
}

func firstNonEmpty(values ...string) string {
	for _, value := range values {
		if trimmed := strings.TrimSpace(value); trimmed != "" {
			return trimmed
		}
	}
	return ""
}
