package server

import (
	"bytes"
	"encoding/json"
	"fmt"
	"io"
	"io/fs"
	"mime"
	"net/http"
	"os/exec"
	"runtime"
	"strconv"
	"strings"
	"sync"
	"time"

	"errors"
	"github.com/xuri/excelize/v2"
	"net"
	"net/url"
	"takealot/pkg/account"
	"takealot/pkg/antbrowser"
	"takealot/pkg/api"
	"takealot/pkg/config"
	"takealot/pkg/db"
	"takealot/pkg/engine"
	"takealot/pkg/proxypool"
	"takealot/pkg/updater"
	"takealot/pkg/workspace"
)

type Server struct {
	// Serialize task starts with connection changes and removal across windows.
	// Do not hold this lock while waiting on the seller API.
	storeLifecycle sync.Mutex
	cfgMgr         *config.Manager
	clientPool     *api.ClientPool
	eng            *engine.Engine
	db             *db.DB
	accountMgr     *account.Manager
	updaterMgr     *updater.Manager
	mux            *http.ServeMux
	distFS         fs.FS
	staticHTML     []byte
	version        string
	preferences    *workspace.PreferencesStore
	antBrowser     *antbrowser.Manager
	antTransport   *antbrowser.Transport
	proxyPool      *proxypool.Manager
	localURL       string
}

func NewServer(cfgMgr *config.Manager, clientPool *api.ClientPool, eng *engine.Engine, database *db.DB, accountMgr *account.Manager, updaterMgr *updater.Manager, distFS fs.FS, staticHTML []byte, version string) *Server {
	s := &Server{
		cfgMgr:     cfgMgr,
		clientPool: clientPool,
		eng:        eng,
		db:         database,
		accountMgr: accountMgr,
		updaterMgr: updaterMgr,
		mux:        http.NewServeMux(),
		distFS:     distFS,
		staticHTML: staticHTML,
		version:    version,
	}
	s.routes()
	return s
}

func (s *Server) Handler() http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		// Restrict local control API to this app's origins; do not expose the
		// logged-in account to arbitrary websites or DNS rebinding hosts.
		host := r.URL.Hostname()
		if host == "" {
			host = r.Host
			if h, _, err := net.SplitHostPort(host); err == nil {
				host = h
			}
		}
		if host != "localhost" && host != "wails.localhost" && host != "wails" && !net.ParseIP(host).IsLoopback() && host != "" {
			jsonResponse(w, 403, map[string]string{"error": "不允许的本地访问地址"})
			return
		}
		if origin := r.Header.Get("Origin"); origin != "" {
			u, err := url.Parse(origin)
			allowed := err == nil && ((u.Host == r.Host && (u.Scheme == "http" || u.Scheme == "https" || u.Scheme == "wails")) || origin == "wails://wails.localhost" || origin == "wails://wails")
			if !allowed {
				jsonResponse(w, 403, map[string]string{"error": "不允许的请求来源"})
				return
			}
		}
		if r.Header.Get("Sec-Fetch-Site") == "cross-site" {
			jsonResponse(w, 403, map[string]string{"error": "不允许跨站请求"})
			return
		}
		if r.Method == http.MethodOptions {
			w.WriteHeader(204)
			return
		}

		path := r.URL.Path

		// Account access, task status and stop operations remain available without VIP.
		if !strings.HasPrefix(path, "/api/") ||
			strings.HasPrefix(path, "/api/account/") || path == "/api/reprice/stop" || path == "/api/reprice/stop_all" || path == "/api/reprice/pause" || path == "/api/reprice/pause_all" ||
			path == "/api/reprice/status" || path == "/api/version" || path == "/api/preferences" {
			s.mux.ServeHTTP(w, r)
			return
		}

		if s.accountMgr != nil && (path == "/api/reprice/start" || path == "/api/reprice/start_all" || path == "/api/follow/start") {
			s.accountMgr.Refresh(r.Context())
			s.eng.CheckMembership()
		}
		// Enforce online membership for business APIs.
		if s.accountMgr != nil && !s.accountMgr.IsValid() {
			w.Header().Set("Content-Type", "application/json; charset=utf-8")
			w.WriteHeader(http.StatusForbidden) // 402
			_ = json.NewEncoder(w).Encode(map[string]any{
				"success": false,
				"error":   "请登录并开通有效 VIP 后使用",
				"code":    "MEMBERSHIP_REQUIRED",
				"account": s.accountMgr.GetStatus(),
			})
			return
		}

		s.mux.ServeHTTP(w, r)
	})
}

func (s *Server) routes() {
	s.mux.HandleFunc("/", s.handleIndex)
	s.mux.HandleFunc("/api/version", s.handleVersion)
	s.mux.HandleFunc("/api/preferences", s.handlePreferences)
	s.mux.HandleFunc("/api/account/status", s.handleAccountStatus)
	s.mux.HandleFunc("/api/account/login", s.handleAccountLogin)
	s.mux.HandleFunc("/api/account/register", s.handleAccountRegister)
	s.mux.HandleFunc("/api/account/logout", s.handleAccountLogout)
	s.mux.HandleFunc("/api/account/change-password", s.handleAccountChangePassword)
	s.mux.HandleFunc("/api/account/refresh", s.handleAccountRefresh)
	s.mux.HandleFunc("/api/config", s.singleStore(s.handleConfig))
	s.mux.HandleFunc("/api/test_auth", s.singleStore(s.handleTestAuth))
	s.mux.HandleFunc("/api/offers", s.withOverview(s.handleOffers))
	s.mux.HandleFunc("/api/targets/prices", s.singleStore(s.handleTargetPrices))
	s.mux.HandleFunc("/api/targets/batch", s.handleBatchTargets)
	s.mux.HandleFunc("/api/targets", s.withOverview(s.handleTargets))
	s.mux.HandleFunc("/api/reprice/start", s.singleStore(s.handleRepriceStart))
	s.mux.HandleFunc("/api/reprice/pause", s.singleStore(s.handleRepricePause))
	s.mux.HandleFunc("/api/reprice/stop", s.singleStore(s.handleRepriceStop))
	s.mux.HandleFunc("/api/reprice/start_all", s.handleRepriceStartAll)
	s.mux.HandleFunc("/api/reprice/stop_all", s.handleRepriceStopAll)
	s.mux.HandleFunc("/api/reprice/pause_all", s.handleRepricePauseAll)
	s.mux.HandleFunc("/api/reprice/status", s.withOverview(s.handleRepriceStatus))
	s.mux.HandleFunc("/api/reprice/history", s.withOverview(s.handleRepriceHistory))
	s.mux.HandleFunc("/api/stores", s.handleStores)
	s.mux.HandleFunc("/api/stores/detail", s.singleStore(s.handleStoreDetail))
	s.mux.HandleFunc("/api/stores/test", s.handleStoreTest)
	s.mux.HandleFunc("/api/stores/sync", s.singleStore(s.handleStoreSync))
	s.mux.HandleFunc("/api/antbrowser/config", s.handleAntBrowserConfig)
	s.mux.HandleFunc("/api/antbrowser/test", s.handleAntBrowserTest)
	s.mux.HandleFunc("/api/antbrowser/status", s.handleAntBrowserStatus)
	s.mux.HandleFunc("/api/antbrowser/kernel", s.handleAntBrowserKernel)
	s.mux.HandleFunc("/api/antbrowser/kernel/download", s.handleAntBrowserKernelDownload)
	s.mux.HandleFunc("/api/antbrowser/launch", s.singleStore(s.handleAntBrowserLaunch))
	s.mux.HandleFunc("/api/antbrowser/stop", s.singleStore(s.handleAntBrowserStop))
	s.mux.HandleFunc("/api/antbrowser/verify", s.singleStore(s.handleAntBrowserVerify))
	s.mux.HandleFunc("/api/antbrowser/check-ip", s.singleStore(s.handleAntBrowserCheckIP))
	s.mux.HandleFunc("/api/proxypool/status", s.handleProxyPoolStatus)
	s.mux.HandleFunc("/api/proxypool/config", s.handleProxyPoolConfig)
	s.mux.HandleFunc("/api/proxypool/kernel", s.handleProxyPoolKernel)
	s.mux.HandleFunc("/api/proxypool/kernel/download", s.handleProxyPoolKernelDownload)
	s.mux.HandleFunc("/api/proxypool/subscriptions/import", s.handleProxyPoolSubscriptionImport)
	s.mux.HandleFunc("/api/proxypool/subscriptions/refresh", s.handleProxyPoolSubscriptionRefresh)
	s.mux.HandleFunc("/api/proxypool/subscriptions", s.handleProxyPoolSubscriptions)
	s.mux.HandleFunc("/api/proxypool/nodes/test", s.handleProxyPoolNodesTest)
	s.mux.HandleFunc("/api/proxypool/nodes", s.handleProxyPoolNodes)
	s.mux.HandleFunc("/api/follow/upload", s.handleFollowUpload)
	s.mux.HandleFunc("/api/follow/template", s.handleFollowTemplate)
	s.mux.HandleFunc("/api/follow/preview", s.singleStore(s.handleFollowPreview))
	s.mux.HandleFunc("/api/follow/start", s.singleStore(s.handleFollowStart))
	s.mux.HandleFunc("/api/follow/history", s.withOverview(s.handleFollowHistory))
	s.mux.HandleFunc("/api/logs/stream", s.withOverview(s.handleLogsStream))
	s.mux.HandleFunc("/api/logs/history", s.withOverview(s.handleLogsHistory))

	// Official Takealot Seller API endpoints
	s.mux.HandleFunc("/api/official/offers", s.singleStore(s.handleOfficialOffers))
	s.mux.HandleFunc("/api/official/offers/all", s.singleStore(s.handleOfficialOffersAll))
	s.mux.HandleFunc("/api/official/offers/count", s.withOverview(s.handleOfficialOffersCount))
	s.mux.HandleFunc("/api/official/offers/single", s.singleStore(s.handleOfficialOfferSingle))
	s.mux.HandleFunc("/api/official/offers/create", s.singleStore(s.handleOfficialOfferCreate))
	s.mux.HandleFunc("/api/official/offers/update", s.singleStore(s.handleOfficialOfferUpdate))
	s.mux.HandleFunc("/api/official/offers/status", s.singleStore(s.handleOfficialOfferStatus))
	s.mux.HandleFunc("/api/official/offers/batch", s.singleStore(s.handleOfficialOfferBatch))
	s.mux.HandleFunc("/api/official/offers/batch/status", s.singleStore(s.handleOfficialBatchStatus))
	s.mux.HandleFunc("/api/official/offers/batch/list", s.withOverview(s.handleOfficialBatchList))
	s.mux.HandleFunc("/api/official/sales", s.singleStore(s.handleOfficialSales))
	s.mux.HandleFunc("/api/official/sales/summary", s.withOverview(s.handleOfficialSalesSummary))
	s.mux.HandleFunc("/api/official/sales/orders", s.withOverview(s.handleOfficialSalesOrders))
	s.mux.HandleFunc("/api/official/sales/orders/invoices", s.singleStore(s.handleOfficialCustomerInvoices))
	s.mux.HandleFunc("/api/official/stock/counts", s.withOverview(s.handleOfficialStockCounts))
	s.mux.HandleFunc("/api/official/stock/health", s.withOverview(s.handleOfficialStockHealth))

	// Inbound & Order Fulfillment endpoints (交货期订单、草稿/确认/已发货单、送仓预约)
	s.mux.HandleFunc("/api/fulfillment/leadtime-orders", s.singleStore(s.handleLeadtimeOrders))
	s.mux.HandleFunc("/api/fulfillment/shipments", s.singleStore(s.handleShipments))
	s.mux.HandleFunc("/api/fulfillment/shipments/create", s.singleStore(s.handleShipmentCreate))
	s.mux.HandleFunc("/api/fulfillment/shipments/status", s.singleStore(s.handleShipmentUpdateStatus))
	s.mux.HandleFunc("/api/fulfillment/shipments/delete", s.singleStore(s.handleShipmentDelete))
	s.mux.HandleFunc("/api/fulfillment/shipments/item/update", s.singleStore(s.handleShipmentItemUpdate))
	s.mux.HandleFunc("/api/fulfillment/offer/quick-update", s.singleStore(s.handleOfferQuickUpdate))
	s.mux.HandleFunc("/api/fulfillment/bookings", s.singleStore(s.handleBookings))
	s.mux.HandleFunc("/api/fulfillment/bookings/create", s.singleStore(s.handleBookingCreate))
	s.mux.HandleFunc("/api/fulfillment/bookings/status", s.singleStore(s.handleBookingStatus))
	s.mux.HandleFunc("/api/fulfillment/bookings/delete", s.singleStore(s.handleBookingDelete))

	// Automatic Updater endpoints
	s.mux.HandleFunc("/api/updater/check", s.handleUpdaterCheck)
	s.mux.HandleFunc("/api/updater/apply", s.handleUpdaterApply)
	s.mux.HandleFunc("/api/updater/progress", s.handleUpdaterProgress)

	// Open external URL in system browser
	s.mux.HandleFunc("/api/open_browser", s.handleOpenBrowser)
}

func jsonResponse(w http.ResponseWriter, status int, data any) {
	w.Header().Set("Content-Type", "application/json; charset=utf-8")
	w.WriteHeader(status)
	_ = json.NewEncoder(w).Encode(data)
}

func (s *Server) handleIndex(w http.ResponseWriter, r *http.Request) {
	if s.distFS != nil {
		path := strings.TrimPrefix(r.URL.Path, "/")
		if path != "" {
			f, err := s.distFS.Open(path)
			if err == nil {
				_ = f.Close()
				http.FileServer(http.FS(s.distFS)).ServeHTTP(w, r)
				return
			}
		}
		// If requesting a route without file extension (SPA navigation), serve index.html
		if indexFile, err := s.distFS.Open("index.html"); err == nil {
			defer indexFile.Close()
			content, _ := io.ReadAll(indexFile)
			w.Header().Set("Content-Type", "text/html; charset=utf-8")
			w.WriteHeader(http.StatusOK)
			_, _ = w.Write(content)
			return
		}
	}

	if len(s.staticHTML) > 0 {
		w.Header().Set("Content-Type", "text/html; charset=utf-8")
		w.WriteHeader(http.StatusOK)
		_, _ = w.Write(s.staticHTML)
		return
	}
	http.NotFound(w, r)
}

func (s *Server) handleVersion(w http.ResponseWriter, r *http.Request) {
	jsonResponse(w, http.StatusOK, map[string]any{
		"version": s.version,
	})
}

func (s *Server) handleUpdaterCheck(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodGet {
		jsonResponse(w, http.StatusMethodNotAllowed, map[string]string{"error": "Method not allowed"})
		return
	}
	if s.updaterMgr == nil {
		jsonResponse(w, http.StatusServiceUnavailable, map[string]string{"error": "更新服务未就绪"})
		return
	}
	force := r.URL.Query().Get("force") == "true"
	info, err := s.updaterMgr.CheckForUpdate(force)
	if err != nil {
		jsonResponse(w, http.StatusInternalServerError, map[string]string{"error": err.Error()})
		return
	}
	jsonResponse(w, http.StatusOK, info)
}

func (s *Server) handleUpdaterApply(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodPost {
		jsonResponse(w, http.StatusMethodNotAllowed, map[string]string{"error": "Method not allowed"})
		return
	}
	if s.updaterMgr == nil {
		jsonResponse(w, http.StatusServiceUnavailable, map[string]string{"error": "更新服务未就绪"})
		return
	}
	var req updater.ApplyRequest
	if r.Body != nil {
		_ = json.NewDecoder(r.Body).Decode(&req)
	}
	if err := s.updaterMgr.StartApply(req.DownloadURL, req.Proxy); err != nil {
		jsonResponse(w, http.StatusBadRequest, map[string]string{"error": err.Error()})
		return
	}
	jsonResponse(w, http.StatusOK, map[string]any{
		"success": true,
		"message": "更新流程已启动，正在后台下载...",
	})
}

func (s *Server) handleUpdaterProgress(w http.ResponseWriter, r *http.Request) {
	if s.updaterMgr == nil {
		jsonResponse(w, http.StatusServiceUnavailable, map[string]string{"error": "更新服务未就绪"})
		return
	}
	jsonResponse(w, http.StatusOK, s.updaterMgr.GetProgress())
}

func (s *Server) handleOpenBrowser(w http.ResponseWriter, r *http.Request) {
	targetURL := strings.TrimSpace(r.URL.Query().Get("url"))
	if targetURL == "" {
		jsonResponse(w, http.StatusBadRequest, map[string]string{"error": "url is required"})
		return
	}
	openSystemBrowser(targetURL)
	jsonResponse(w, http.StatusOK, map[string]bool{"success": true})
}

func openSystemBrowser(targetURL string) {
	var cmd *exec.Cmd
	switch runtime.GOOS {
	case "darwin":
		cmd = exec.Command("open", targetURL)
	case "windows":
		cmd = exec.Command("rundll32", "url.dll,FileProtocolHandler", targetURL)
	case "linux":
		cmd = exec.Command("xdg-open", targetURL)
	default:
		return
	}
	_ = cmd.Start()
}

func (s *Server) accountReady(w http.ResponseWriter, r *http.Request, method string) bool {
	w.Header().Set("Cache-Control", "no-store")
	if r.Method != method {
		jsonResponse(w, 405, map[string]string{"error": "Method not allowed"})
		return false
	}
	if s.accountMgr == nil {
		jsonResponse(w, 503, map[string]string{"error": "会员服务未配置"})
		return false
	}
	if method == "POST" && !strings.HasPrefix(r.Header.Get("Content-Type"), "application/json") {
		jsonResponse(w, 415, map[string]string{"error": "Use application/json"})
		return false
	}
	r.Body = http.MaxBytesReader(w, r.Body, 16384)
	return true
}
func accountError(w http.ResponseWriter, err error) {
	status := 503
	code := "service_unavailable"
	message := "会员服务暂时不可用"
	var e *account.APIError
	if errors.As(err, &e) {
		status = e.Status
		code = e.Code
		message = e.Message
	}
	switch code {
	case "session_limit_reached":
		message = "登录会话已达上限，请在其他客户端退出，或联系管理员撤销旧会话"
	case "invalid_credentials":
		message = "账号或密码错误，或账号已停用"
	case "account_conflict":
		message = "用户名或邮箱已被使用"
	case "rate_limited":
		message = "操作过于频繁，请稍后重试"
	case "invalid_input":
		message = "请检查用户名、邮箱和密码格式"
	}
	jsonResponse(w, status, map[string]string{"error": message, "code": code})
}
func (s *Server) handleAccountStatus(w http.ResponseWriter, r *http.Request) {
	if !s.accountReady(w, r, "GET") {
		return
	}
	jsonResponse(w, 200, s.accountMgr.GetStatus())
}
func (s *Server) handleAccountRefresh(w http.ResponseWriter, r *http.Request) {
	if !s.accountReady(w, r, "POST") {
		return
	}
	state := s.accountMgr.Refresh(r.Context())
	s.eng.CheckMembership()
	jsonResponse(w, 200, state)
}
func (s *Server) handleAccountLogin(w http.ResponseWriter, r *http.Request) {
	if !s.accountReady(w, r, "POST") {
		return
	}
	var in struct {
		Identifier string `json:"identifier"`
		Password   string `json:"password"`
	}
	if json.NewDecoder(r.Body).Decode(&in) != nil {
		jsonResponse(w, 400, map[string]string{"error": "请求格式错误"})
		return
	}
	state, err := s.accountMgr.Login(r.Context(), strings.TrimSpace(in.Identifier), in.Password)
	if err != nil {
		accountError(w, err)
		return
	}
	s.eng.CheckMembership()
	jsonResponse(w, 200, state)
}
func (s *Server) handleAccountRegister(w http.ResponseWriter, r *http.Request) {
	if !s.accountReady(w, r, "POST") {
		return
	}
	var in struct {
		Username string `json:"username"`
		Email    string `json:"email"`
		Password string `json:"password"`
	}
	if json.NewDecoder(r.Body).Decode(&in) != nil {
		jsonResponse(w, 400, map[string]string{"error": "请求格式错误"})
		return
	}
	if err := s.accountMgr.Register(r.Context(), in.Username, in.Email, in.Password); err != nil {
		accountError(w, err)
		return
	}
	jsonResponse(w, 201, map[string]bool{"ok": true})
}
func (s *Server) handleAccountLogout(w http.ResponseWriter, r *http.Request) {
	if !s.accountReady(w, r, "POST") {
		return
	}
	s.eng.StopAll()
	if err := s.accountMgr.Logout(r.Context()); err != nil {
		accountError(w, err)
		return
	}
	jsonResponse(w, 200, s.accountMgr.GetStatus())
}
func (s *Server) handleAccountChangePassword(w http.ResponseWriter, r *http.Request) {
	if !s.accountReady(w, r, "POST") {
		return
	}
	var in struct {
		OldPassword string `json:"old_password"`
		NewPassword string `json:"new_password"`
	}
	if json.NewDecoder(r.Body).Decode(&in) != nil {
		jsonResponse(w, 400, map[string]string{"error": "请求格式错误"})
		return
	}
	s.eng.StopAll()
	if err := s.accountMgr.ChangePassword(r.Context(), in.OldPassword, in.NewPassword); err != nil {
		accountError(w, err)
		return
	}
	jsonResponse(w, 200, map[string]any{"success": true, "message": "密码修改成功，请使用新密码重新登录"})
}

func (s *Server) handleConfig(w http.ResponseWriter, r *http.Request, store *db.Store) {
	switch r.Method {
	case http.MethodGet:
		targets, err := s.db.LoadStoreTargets(store.ID)
		if err != nil {
			storeError(w, err)
			return
		}
		jsonResponse(w, http.StatusOK, config.Config{
			Authorization:     store.Authorization,
			PriceDecreaseStep: store.PriceDecreaseStep, PriceIncreaseStep: store.PriceIncreaseStep,
			RRPPercentage: store.RRPPercentage, IntervalMinutes: store.IntervalMinutes,
			BulkStock: store.BulkStock, MaxFetchOffers: store.MaxFetchOffers,
			MinPriceRatio: store.MinPriceRatio, Targets: targets,
		})
	case http.MethodPost:
		var patch struct {
			config.Config
			Authorization *string `json:"authorization"`
		}
		if err := json.NewDecoder(r.Body).Decode(&patch); err != nil {
			jsonResponse(w, http.StatusBadRequest, map[string]string{"error": "无效店铺配置"})
			return
		}
		updated, err := s.updateStore(store.ID, func(st *db.Store) error {
			if patch.Authorization != nil {
				st.Authorization = *patch.Authorization
			}
			if patch.PriceDecreaseStep > 0 {
				st.PriceDecreaseStep = patch.PriceDecreaseStep
			}
			if patch.PriceIncreaseStep > 0 {
				st.PriceIncreaseStep = patch.PriceIncreaseStep
			}
			if patch.RRPPercentage >= 100 {
				st.RRPPercentage = patch.RRPPercentage
			}
			if patch.IntervalMinutes > 0 {
				st.IntervalMinutes = patch.IntervalMinutes
			}
			if patch.BulkStock > 0 {
				st.BulkStock = patch.BulkStock
			}
			if patch.MaxFetchOffers > 0 {
				st.MaxFetchOffers = patch.MaxFetchOffers
			}
			if patch.MinPriceRatio > 0 {
				st.MinPriceRatio = patch.MinPriceRatio
			}
			return nil
		})
		if err != nil {
			storeError(w, err)
			return
		}
		if s.eng != nil {
			s.eng.Log("店铺配置已更新", "INFO", updated.ID, updated.Name)
		}
		jsonResponse(w, http.StatusOK, map[string]any{"success": true, "message": "配置保存成功"})
	default:
		http.Error(w, "Method not allowed", http.StatusMethodNotAllowed)
	}
}

func (s *Server) handleTestAuth(w http.ResponseWriter, r *http.Request, store *db.Store) {
	if r.Method != http.MethodPost {
		http.Error(w, "Method not allowed", http.StatusMethodNotAllowed)
		return
	}
	client := s.storeClient(w, r, store)
	if client == nil {
		return
	}
	res := client.TestConnection()
	storeName, storeID := store.Name, store.ID
	if res.Success {
		if seller, err := client.GetSellerInfo(); err == nil && seller != nil && seller.DisplayName != "" {
			_ = s.db.SetSellerName(store.ID, store.Authorization, seller.DisplayName)
		}
		s.eng.Log(fmt.Sprintf("🔑 店铺 [%s] %s", storeName, res.Message), "SUCCESS", storeID, storeName)
	} else {
		s.eng.Log(fmt.Sprintf("⚠️ 店铺 [%s] %s", storeName, res.Message), "WARN", storeID, storeName)
	}
	jsonResponse(w, http.StatusOK, res)
}

type OfferViewModel struct {
	Key             string `json:"key"`
	TSINID          string `json:"tsin_id"`
	PLID            string `json:"plid"`
	Title           string `json:"title"`
	SellingPrice    int    `json:"selling_price"`
	RRP             int    `json:"rrp"`
	Stock           int    `json:"stock"`
	DateModified    string `json:"date_modified"`
	Selected        bool   `json:"selected"`
	MinPrice        int    `json:"min_price"`
	MaxPrice        int    `json:"max_price"`
	BestPrice       int    `json:"best_price"`
	CompetingOffers int    `json:"competing_offers"`
	PriorityStatus  string `json:"priority_status"` // "winning", "losing", "solo"
	PriceDiff       int    `json:"price_diff"`
	ImageURL        string `json:"image_url"`
	ImageLargeURL   string `json:"image_large_url"`
	StoreID         string `json:"store_id,omitempty"`
	StoreName       string `json:"store_name,omitempty"`
}

func (s *Server) handleOffers(w http.ResponseWriter, r *http.Request, store *db.Store) {
	if r.Method != http.MethodGet {
		http.Error(w, "Method not allowed", http.StatusMethodNotAllowed)
		return
	}

	if store.ID == "all" {
		stores, err := s.db.GetStores()
		if err != nil || len(stores) == 0 {
			jsonResponse(w, http.StatusOK, map[string]any{
				"success": true,
				"total":   0,
				"offers":  []OfferViewModel{},
				"source":  "cache",
			})
			return
		}

		storeNameMap := make(map[string]string)
		for _, st := range stores {
			storeNameMap[st.ID] = st.Name
		}

		allTargets, _ := s.db.LoadStoreTargets("all")
		cached, err := s.db.LoadStoreCachedOffers("all")
		if err == nil {
			parsed := make([]OfferViewModel, 0, len(cached))
			for _, c := range cached {
				targetInfo, exists := allTargets[c.StoreID+":"+c.Key]
				if !exists {
					targetInfo = allTargets[c.StoreID+":"+c.TSINID]
				}
				sName := storeNameMap[c.StoreID]
				if sName == "" {
					sName = c.StoreID
				}
				parsed = append(parsed, OfferViewModel{
					Key:             c.Key,
					TSINID:          c.TSINID,
					PLID:            c.PLID,
					Title:           c.Title,
					SellingPrice:    c.SellingPrice,
					RRP:             c.RRP,
					Stock:           c.Stock,
					DateModified:    c.DateModified,
					Selected:        targetInfo.Selected,
					MinPrice:        targetInfo.MinPrice,
					MaxPrice:        targetInfo.MaxPrice,
					BestPrice:       c.BestPrice,
					CompetingOffers: c.CompetingOffers,
					PriorityStatus:  c.PriorityStatus,
					PriceDiff:       c.PriceDiff,
					ImageURL:        c.ImageURL,
					ImageLargeURL:   c.ImageLargeURL,
					StoreID:         c.StoreID,
					StoreName:       sName,
				})
			}
			jsonResponse(w, http.StatusOK, map[string]any{
				"success": true,
				"total":   len(parsed),
				"offers":  parsed,
				"source":  "cache",
			})
			return
		}
		storeError(w, err)
		return
	}

	targets := make(map[string]config.Target)
	if s.db != nil {
		targets, _ = s.db.LoadStoreTargets(store.ID)
	}
	forceSync := r.URL.Query().Get("sync") == "true"

	// 1. 优先从本地 SQLite 秒级读取（彻底消除打开页面发起 1000 次 API 的性能与限流问题）
	if !forceSync {
		cached, err := s.db.LoadStoreCachedOffers(store.ID)
		if err == nil && len(cached) > 0 {
			parsed := make([]OfferViewModel, 0, len(cached))
			for _, c := range cached {
				targetInfo, exists := targets[c.Key]
				if !exists {
					targetInfo = targets[c.TSINID]
				}
				parsed = append(parsed, OfferViewModel{
					Key:             c.Key,
					TSINID:          c.TSINID,
					PLID:            c.PLID,
					Title:           c.Title,
					SellingPrice:    c.SellingPrice,
					RRP:             c.RRP,
					Stock:           c.Stock,
					DateModified:    c.DateModified,
					Selected:        targetInfo.Selected,
					MinPrice:        targetInfo.MinPrice,
					MaxPrice:        targetInfo.MaxPrice,
					BestPrice:       c.BestPrice,
					CompetingOffers: c.CompetingOffers,
					PriorityStatus:  c.PriorityStatus,
					PriceDiff:       c.PriceDiff,
					ImageURL:        c.ImageURL,
					ImageLargeURL:   c.ImageLargeURL,
					StoreID:         store.ID,
					StoreName:       store.Name,
				})
			}
			jsonResponse(w, http.StatusOK, map[string]any{
				"success": true,
				"total":   len(parsed),
				"offers":  parsed,
				"source":  "cache",
			})
			return
		}
	}

	// 2. 本地尚无缓存或用户主动请求同步（sync=true）：
	maxFetch := store.MaxFetchOffers
	if maxFetch <= 0 {
		maxFetch = 1000
	}

	if store.Authorization == "" && !forceSync {
		jsonResponse(w, http.StatusOK, map[string]any{"success": true, "total": 0, "offers": []OfferViewModel{}, "source": "cache"})
		return
	}
	client := s.storeClient(w, r, store)
	if client == nil {
		return
	}
	rawOffers, err := client.GetAllOffers(maxFetch)
	if err != nil {
		jsonResponse(w, http.StatusInternalServerError, map[string]any{"success": false, "error": err.Error()})
		return
	}

	// 同步只更新平台商品数据，防亏底价必须由商家明确修改。
	cachedItems := make([]db.CachedOffer, 0, len(rawOffers))
	for _, item := range rawOffers {
		tsinStr := strconv.FormatInt(item.TSINID, 10)
		plidStr := api.AnyToString(item.TSIN.ProductlineID)
		key := fmt.Sprintf("%s/%s", tsinStr, plidStr)
		curPlatformPrice := int(item.SellingPrice)

		cachedItems = append(cachedItems, db.CachedOffer{
			Key:             key,
			TSINID:          tsinStr,
			PLID:            plidStr,
			Title:           item.TSIN.Title,
			SellingPrice:    curPlatformPrice,
			RRP:             int(item.RRP),
			Stock:           item.TotalMerchantStock,
			DateModified:    item.DateModified,
			BestPrice:       0,
			CompetingOffers: 1,
			PriorityStatus:  "solo",
			PriceDiff:       0,
			ImageURL:        item.TSIN.ImageURL,
			ImageLargeURL:   api.GetLargeImageURL(item.TSIN.ImageURL),
		})
	}

	// 持久化到 SQLite（内部自动保留已有的竞品价格）
	if s.db != nil {
		_ = s.db.SaveStoreCachedOffers(store.ID, cachedItems)
		// 同步期间可能有用户保存配置，重新读取以返回最新底价。
		targets, _ = s.db.LoadStoreTargets(store.ID)
	}

	// 从本地 SQLite 重载并组装返回，保证数据完整性
	parsed := []OfferViewModel{}
	if s.db != nil {
		if reloaded, err := s.db.LoadStoreCachedOffers(store.ID); err == nil && len(reloaded) > 0 {
			parsed = make([]OfferViewModel, 0, len(reloaded))
			for _, c := range reloaded {
				targetInfo, exists := targets[c.Key]
				if !exists {
					targetInfo = targets[c.TSINID]
				}
				parsed = append(parsed, OfferViewModel{
					Key:             c.Key,
					TSINID:          c.TSINID,
					PLID:            c.PLID,
					Title:           c.Title,
					SellingPrice:    c.SellingPrice,
					RRP:             c.RRP,
					Stock:           c.Stock,
					DateModified:    c.DateModified,
					Selected:        targetInfo.Selected,
					MinPrice:        targetInfo.MinPrice,
					MaxPrice:        targetInfo.MaxPrice,
					BestPrice:       c.BestPrice,
					CompetingOffers: c.CompetingOffers,
					PriorityStatus:  c.PriorityStatus,
					PriceDiff:       c.PriceDiff,
					ImageURL:        c.ImageURL,
					ImageLargeURL:   c.ImageLargeURL,
					StoreID:         store.ID,
					StoreName:       store.Name,
				})
			}
		}
	}

	jsonResponse(w, http.StatusOK, map[string]any{
		"success": true,
		"total":   len(parsed),
		"offers":  parsed,
		"source":  "live_sync",
	})
}

func (s *Server) handleTargetPrices(w http.ResponseWriter, r *http.Request, store *db.Store) {
	if r.Method != http.MethodPost {
		http.Error(w, "Method not allowed", http.StatusMethodNotAllowed)
		return
	}
	var req struct {
		Items []struct {
			Key      string                 `json:"key"`
			MinPrice int                    `json:"min_price"`
			MaxPrice int                    `json:"max_price"`
			Expected *config.TargetSnapshot `json:"expected,omitempty"`
		} `json:"items"`
	}
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil || len(req.Items) == 0 {
		jsonResponse(w, http.StatusBadRequest, map[string]any{"error": "请提交有效的规格底价配置"})
		return
	}
	cached, err := s.db.LoadStoreCachedOffers(store.ID)
	if err != nil {
		jsonResponse(w, http.StatusInternalServerError, map[string]any{"error": "读取店铺规格失败"})
		return
	}
	known := make(map[string]bool, len(cached))
	for _, offer := range cached {
		known[offer.Key] = true
	}
	targets := make(map[string]config.Target, len(req.Items))
	for _, item := range req.Items {
		if !known[item.Key] {
			jsonResponse(w, http.StatusBadRequest, map[string]any{"error": "规格不属于当前店铺，请重新同步商品"})
			return
		}
		if _, exists := targets[item.Key]; exists {
			jsonResponse(w, http.StatusBadRequest, map[string]any{"error": "规格配置重复"})
			return
		}
		if item.MinPrice <= 0 || item.MaxPrice < 0 || (item.MaxPrice > 0 && item.MaxPrice < item.MinPrice) {
			jsonResponse(w, http.StatusBadRequest, map[string]any{"error": "底价须大于 0，封顶价不能低于底价"})
			return
		}
		targets[item.Key] = config.Target{MinPrice: item.MinPrice, MaxPrice: item.MaxPrice, Expected: item.Expected}
	}
	if err := s.db.SaveStoreTargetPrices(store.ID, targets); err != nil {
		if errors.Is(err, db.ErrTargetConflict) {
			storeError(w, err)
			return
		}
		jsonResponse(w, http.StatusInternalServerError, map[string]any{"error": "规格底价保存失败"})
		return
	}
	jsonResponse(w, http.StatusOK, map[string]any{"success": true, "message": "规格底价和封顶价已保存"})
}

func (s *Server) handleRepriceStart(w http.ResponseWriter, r *http.Request, store *db.Store) {
	if r.Method != http.MethodPost {
		http.Error(w, "Method not allowed", http.StatusMethodNotAllowed)
		return
	}
	s.storeLifecycle.Lock()
	ok, msg := s.eng.StartReprice(store.ID)
	s.storeLifecycle.Unlock()
	jsonResponse(w, http.StatusOK, map[string]any{"success": ok, "message": msg})
}

// Older clients sent an empty POST. It can only pause, never resume a store.
func requestedPause(r *http.Request) (bool, error) {
	req := struct {
		Paused bool `json:"paused"`
	}{Paused: true}
	err := json.NewDecoder(r.Body).Decode(&req)
	if errors.Is(err, io.EOF) {
		return true, nil
	}
	return req.Paused, err
}

func (s *Server) handleRepricePause(w http.ResponseWriter, r *http.Request, store *db.Store) {
	if r.Method != http.MethodPost {
		http.Error(w, "Method not allowed", http.StatusMethodNotAllowed)
		return
	}
	paused, err := requestedPause(r)
	if err != nil {
		jsonResponse(w, http.StatusBadRequest, map[string]string{"error": "暂停状态格式错误"})
		return
	}
	ok, msg := s.eng.SetRepricePaused(store.ID, paused)
	jsonResponse(w, http.StatusOK, map[string]any{"success": ok, "message": msg})
}

func (s *Server) handleRepriceStop(w http.ResponseWriter, r *http.Request, store *db.Store) {
	if r.Method != http.MethodPost {
		http.Error(w, "Method not allowed", http.StatusMethodNotAllowed)
		return
	}
	ok, msg := s.eng.StopReprice(store.ID)
	jsonResponse(w, http.StatusOK, map[string]any{"success": ok, "message": msg})
}

func (s *Server) handleRepriceStartAll(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodPost {
		http.Error(w, "Method not allowed", http.StatusMethodNotAllowed)
		return
	}
	if id, err := requestStoreID(r); err != nil || id != "all" {
		storeError(w, db.ErrStoreID)
		return
	}
	if s.db == nil {
		storeError(w, db.ErrStoreID)
		return
	}
	stores, err := s.db.StoreSummaries()
	if err != nil {
		storeError(w, err)
		return
	}
	if len(stores) == 0 {
		jsonResponse(w, http.StatusBadRequest, map[string]string{"error": "请先添加店铺"})
		return
	}
	s.storeLifecycle.Lock()
	results := s.eng.StartAll()
	s.storeLifecycle.Unlock()
	jsonResponse(w, http.StatusOK, map[string]any{"success": true, "results": results})
}

func (s *Server) handleRepricePauseAll(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodPost {
		http.Error(w, "Method not allowed", http.StatusMethodNotAllowed)
		return
	}
	if id, err := requestStoreID(r); err != nil || id != "all" {
		storeError(w, db.ErrStoreID)
		return
	}
	paused, err := requestedPause(r)
	if err != nil {
		jsonResponse(w, http.StatusBadRequest, map[string]string{"error": "暂停状态格式错误"})
		return
	}
	results := s.eng.SetAllPaused(paused)
	jsonResponse(w, http.StatusOK, map[string]any{"success": true, "results": results})
}

func (s *Server) handleRepriceStopAll(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodPost {
		http.Error(w, "Method not allowed", http.StatusMethodNotAllowed)
		return
	}
	if id, err := requestStoreID(r); err != nil || id != "all" {
		storeError(w, db.ErrStoreID)
		return
	}
	results := s.eng.StopAll()
	jsonResponse(w, http.StatusOK, map[string]any{"success": true, "results": results})
}

func (s *Server) handleRepriceStatus(w http.ResponseWriter, r *http.Request, store *db.Store) {
	status := s.eng.GetStatus(store.ID)
	if store.ID != "all" {
		status.StoreName = store.Name
	}
	jsonResponse(w, http.StatusOK, status)
}

func (s *Server) handleFollowUpload(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodPost {
		http.Error(w, "Method not allowed", http.StatusMethodNotAllowed)
		return
	}

	var file io.Reader
	mediaType, _, _ := mime.ParseMediaType(r.Header.Get("Content-Type"))
	if mediaType == "application/json" {
		// JSON decodes the Base64 string into the original XLSX bytes without
		// relying on the WebView's file-backed multipart request stream.
		var payload struct {
			FileData []byte `json:"file_data"`
			FileSize int64  `json:"file_size"`
		}
		if err := json.NewDecoder(r.Body).Decode(&payload); err != nil {
			jsonResponse(w, http.StatusBadRequest, map[string]any{"success": false, "error": "上传文件数据无效，请重新选择 Excel 文件"})
			return
		}
		if len(payload.FileData) == 0 {
			jsonResponse(w, http.StatusBadRequest, map[string]any{"success": false, "error": "上传文件为空，请重新选择 Excel 文件"})
			return
		}
		if payload.FileSize != int64(len(payload.FileData)) {
			jsonResponse(w, http.StatusBadRequest, map[string]any{"success": false, "error": "上传文件内容不完整，请重新选择 Excel 文件"})
			return
		}
		file = bytes.NewReader(payload.FileData)
	} else {
		// Keep multipart uploads working for existing browser clients.
		upload, _, err := r.FormFile("file")
		if r.MultipartForm != nil {
			defer r.MultipartForm.RemoveAll()
		}
		if err != nil {
			jsonResponse(w, http.StatusBadRequest, map[string]any{"success": false, "error": "请选择上传文件"})
			return
		}
		defer upload.Close()
		file = upload
	}

	xlsx, err := excelize.OpenReader(file)
	if err != nil {
		jsonResponse(w, http.StatusBadRequest, map[string]any{"success": false, "error": fmt.Sprintf("Excel 打开失败: %v", err)})
		return
	}
	defer xlsx.Close()

	sheets := xlsx.GetSheetList()
	if len(sheets) == 0 {
		jsonResponse(w, http.StatusBadRequest, map[string]any{"success": false, "error": "Excel 工作表为空"})
		return
	}

	rows, err := xlsx.GetRows(sheets[0])
	if err != nil || len(rows) < 2 {
		jsonResponse(w, http.StatusBadRequest, map[string]any{"success": false, "error": "未读取到数据行"})
		return
	}

	header := rows[0]
	urlIdx, stockIdx, minPriceIdx, tsinIdx, priceIdx, maxPriceIdx := -1, -1, -1, -1, -1, -1
	for idx, h := range header {
		h = strings.TrimSpace(h)
		hu := strings.ToUpper(strings.ReplaceAll(strings.ReplaceAll(h, " ", ""), "_", ""))
		if strings.Contains(hu, "URL") || strings.Contains(h, "链接") || hu == "PLID" {
			urlIdx = idx
		} else if strings.Contains(hu, "TSIN") {
			tsinIdx = idx
		} else if strings.Contains(h, "封顶") || strings.Contains(h, "最高") || hu == "MAXPRICE" {
			maxPriceIdx = idx
		} else if strings.Contains(h, "初始售价") || h == "售价" || hu == "SELLINGPRICE" {
			priceIdx = idx
		} else if strings.Contains(h, "库存") || strings.Contains(hu, "STOCK") {
			stockIdx = idx
		} else if strings.Contains(h, "最低") || strings.Contains(h, "底价") || hu == "PRICE" || hu == "MINPRICE" {
			minPriceIdx = idx
		}
	}
	if urlIdx < 0 {
		// Older three-column files used positional headers.
		urlIdx, stockIdx, minPriceIdx = 2, 0, 1
	}

	var items []engine.FollowItem
	for rowIndex, row := range rows[1:] {
		if urlIdx >= len(row) {
			continue
		}
		u := strings.TrimSpace(row[urlIdx])
		if u == "" {
			continue
		}
		item := engine.FollowItem{URL: u, Stock: 1}
		for _, field := range []struct {
			index int
			name  string
			value *int
		}{
			{stockIdx, "库存", &item.Stock}, {minPriceIdx, "底价", &item.MinPrice},
			{priceIdx, "初始售价", &item.SellingPrice}, {maxPriceIdx, "封顶价", &item.MaxPrice},
		} {
			if field.index >= 0 && field.index < len(row) && strings.TrimSpace(row[field.index]) != "" {
				value, err := strconv.Atoi(strings.TrimSpace(row[field.index]))
				if err != nil || value < 0 || (field.index == stockIdx && value == 0) {
					jsonResponse(w, http.StatusBadRequest, map[string]any{"success": false, "error": fmt.Sprintf("Excel 第 %d 行的%s必须填写有效整数，库存须大于 0", rowIndex+2, field.name)})
					return
				}
				*field.value = value
			}
		}
		if tsinIdx >= 0 && tsinIdx < len(row) {
			item.TSINID = strings.TrimSpace(row[tsinIdx])
		}
		items = append(items, item)
	}

	jsonResponse(w, http.StatusOK, map[string]any{
		"success": true,
		"total":   len(items),
		"items":   items,
	})
}

func (s *Server) handleFollowTemplate(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodGet {
		http.Error(w, "Method not allowed", http.StatusMethodNotAllowed)
		return
	}

	w.Header().Set("Content-Type", "application/vnd.openxmlformats-officedocument.spreadsheetml.sheet")
	w.Header().Set("Content-Disposition", "attachment; filename=\"批量导入模板.xlsx\"")

	// Always generate the current template; old on-disk templates lack per-variant columns.
	f := excelize.NewFile()
	defer f.Close()
	sheet := f.GetSheetName(0)
	_ = f.SetCellValue(sheet, "A1", "库存")
	_ = f.SetCellValue(sheet, "B1", "最低价")
	_ = f.SetCellValue(sheet, "C1", "URL")
	_ = f.SetCellValue(sheet, "D1", "TSIN（可选）")
	_ = f.SetCellValue(sheet, "E1", "初始售价（可选）")
	_ = f.SetCellValue(sheet, "F1", "封顶价（可选）")
	_ = f.SetCellValue(sheet, "A2", 10)
	_ = f.SetCellValue(sheet, "B2", 150)
	_ = f.SetCellValue(sheet, "C2", "https://www.takealot.com/mens-short-sleeve-serengeti-2-tone-bush-shirt/PLID60569699?colour_variant=Green&size=5XL")
	_ = f.SetColWidth(sheet, "A", "B", 14)
	_ = f.SetColWidth(sheet, "C", "C", 65)
	_ = f.SetColWidth(sheet, "D", "F", 23)

	_ = f.Write(w)
}

func (s *Server) handleFollowPreview(w http.ResponseWriter, r *http.Request, store *db.Store) {
	if r.Method != http.MethodPost {
		http.Error(w, "Method not allowed", http.StatusMethodNotAllowed)
		return
	}
	var req struct {
		Items []engine.FollowItem `json:"items"`
	}
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil || len(req.Items) == 0 {
		jsonResponse(w, http.StatusBadRequest, map[string]any{"error": "请先导入商品链接"})
		return
	}
	if strings.TrimSpace(store.Authorization) == "" {
		jsonResponse(w, http.StatusBadRequest, map[string]string{"error": "请先配置店铺 API 授权"})
		return
	}
	preview, err := s.eng.PreviewFollowBatch(r.Context(), store.ID, req.Items)
	if err != nil {
		jsonResponse(w, http.StatusBadGateway, map[string]any{"error": err.Error()})
		return
	}
	jsonResponse(w, http.StatusOK, map[string]any{"success": true, "variants": preview.Variants, "errors": preview.Errors})
}

func (s *Server) handleFollowStart(w http.ResponseWriter, r *http.Request, store *db.Store) {
	if r.Method != http.MethodPost {
		http.Error(w, "Method not allowed", http.StatusMethodNotAllowed)
		return
	}

	storeID := store.ID

	var req struct {
		Items []engine.FollowItem `json:"items"`
	}
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
		jsonResponse(w, http.StatusBadRequest, map[string]any{"error": err.Error()})
		return
	}

	if strings.TrimSpace(store.Authorization) == "" {
		jsonResponse(w, http.StatusBadRequest, map[string]string{"error": "请先配置店铺 API 授权"})
		return
	}
	if err := engine.ValidateFollowItems(req.Items); err != nil {
		jsonResponse(w, http.StatusBadRequest, map[string]any{"error": err.Error()})
		return
	}
	s.storeLifecycle.Lock()
	ok, msg := s.eng.RunFollowBatch(storeID, req.Items)
	s.storeLifecycle.Unlock()
	jsonResponse(w, http.StatusOK, map[string]any{"success": ok, "message": msg})
}

func (s *Server) handleLogsStream(w http.ResponseWriter, r *http.Request, store *db.Store) {
	flusher, ok := w.(http.Flusher)
	if !ok {
		http.Error(w, "Streaming unsupported", http.StatusInternalServerError)
		return
	}

	w.Header().Set("Content-Type", "text/event-stream")
	w.Header().Set("Cache-Control", "no-cache")
	w.Header().Set("Connection", "keep-alive")

	ch := s.eng.SubscribeLogs()
	defer s.eng.UnsubscribeLogs(ch)

	// Send recent logs first
	for _, entry := range s.eng.GetRecentLogs() {
		if store.ID != "all" && entry.StoreID != store.ID {
			continue
		}
		data, _ := json.Marshal(entry)
		_, _ = fmt.Fprintf(w, "data: %s\n\n", string(data))
	}
	flusher.Flush()

	notify := r.Context().Done()
	for {
		select {
		case <-notify:
			return
		case entry, ok := <-ch:
			if !ok {
				return
			}
			if store.ID != "all" && entry.StoreID != store.ID {
				continue
			}
			data, _ := json.Marshal(entry)
			_, _ = fmt.Fprintf(w, "data: %s\n\n", string(data))
			flusher.Flush()
		}
	}
}

func (s *Server) handleLogsHistory(w http.ResponseWriter, r *http.Request, store *db.Store) {
	logs := s.eng.GetRecentLogs()
	filtered := logs[:0]
	for _, entry := range logs {
		if store.ID == "all" || entry.StoreID == store.ID {
			filtered = append(filtered, entry)
		}
	}
	jsonResponse(w, http.StatusOK, filtered)
}

// --- Official Takealot Seller API Handlers ---

func (s *Server) handleOfficialOffers(w http.ResponseWriter, r *http.Request, store *db.Store) {
	if r.Method != http.MethodGet {
		http.Error(w, "Method not allowed", http.StatusMethodNotAllowed)
		return
	}
	page, _ := strconv.Atoi(r.URL.Query().Get("page"))
	pageSize, _ := strconv.Atoi(r.URL.Query().Get("page_size"))
	filter := r.URL.Query().Get("filter")

	client := s.storeClient(w, r, store)
	if client == nil {
		return
	}
	res, err := client.GetOfficialOffers(page, pageSize, filter)
	if err != nil {
		jsonResponse(w, http.StatusInternalServerError, map[string]any{"success": false, "error": err.Error()})
		return
	}
	jsonResponse(w, http.StatusOK, res)
}

func (s *Server) handleOfficialOffersAll(w http.ResponseWriter, r *http.Request, store *db.Store) {
	if r.Method != http.MethodGet {
		http.Error(w, "Method not allowed", http.StatusMethodNotAllowed)
		return
	}
	maxItems, _ := strconv.Atoi(r.URL.Query().Get("max_items"))
	if maxItems <= 0 || maxItems > 10000 {
		maxItems = 10000
	}

	client := s.storeClient(w, r, store)
	if client == nil {
		return
	}
	res, err := client.GetAllOfficialOffers(maxItems)
	if err != nil {
		jsonResponse(w, http.StatusInternalServerError, map[string]any{"success": false, "error": err.Error()})
		return
	}
	jsonResponse(w, http.StatusOK, map[string]any{
		"page_size":     res.PageSize,
		"page_number":   res.PageNumber,
		"total_results": res.TotalResults,
		"offers":        res.Offers,
		"store_id":      store.ID,
		"store_name":    store.Name,
	})
}

func (s *Server) handleOfficialOffersCount(w http.ResponseWriter, r *http.Request, store *db.Store) {
	if r.Method != http.MethodGet {
		http.Error(w, "Method not allowed", http.StatusMethodNotAllowed)
		return
	}

	if store.ID == "all" {
		stores, err := s.db.GetStores()
		if err != nil || len(stores) == 0 {
			jsonResponse(w, http.StatusOK, map[string]any{"count": 0})
			return
		}
		totalCount := 0
		var mu sync.Mutex
		var wg sync.WaitGroup
		for _, st := range stores {
			if st.Authorization == "" {
				continue
			}
			wg.Add(1)
			go func(store db.Store) {
				defer wg.Done()
				client := s.clientPool.GetOrCreate(store.ID, store.Authorization, store.ProxyURL).WithContext(r.Context())
				count, err := client.GetOfficialOffersCount()
				if err == nil {
					mu.Lock()
					totalCount += count
					mu.Unlock()
				}
			}(st)
		}
		wg.Wait()
		jsonResponse(w, http.StatusOK, map[string]any{"count": totalCount})
		return
	}

	client := s.storeClient(w, r, store)
	if client == nil {
		return
	}
	count, err := client.GetOfficialOffersCount()
	if err != nil {
		jsonResponse(w, http.StatusInternalServerError, map[string]any{"success": false, "error": err.Error()})
		return
	}
	jsonResponse(w, http.StatusOK, map[string]any{"count": count})
}

func (s *Server) handleOfficialOfferUpdate(w http.ResponseWriter, r *http.Request, store *db.Store) {
	if r.Method != http.MethodPatch && r.Method != http.MethodPost {
		http.Error(w, "Method not allowed", http.StatusMethodNotAllowed)
		return
	}
	var req struct {
		OfferID      string         `json:"offer_id"`
		TSINID       string         `json:"tsin_id,omitempty"`
		StoreID      string         `json:"store_id,omitempty"`
		SellingPrice *int           `json:"selling_price,omitempty"`
		RRP          *int           `json:"rrp,omitempty"`
		LeadtimeDays *int           `json:"leadtime_days,omitempty"`
		Status       *string        `json:"status,omitempty"`
		MinPrice     *int           `json:"min_price,omitempty"`
		TargetKey    string         `json:"target_key,omitempty"`
		Extra        map[string]any `json:"extra,omitempty"`
	}
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
		jsonResponse(w, http.StatusBadRequest, map[string]any{"error": err.Error()})
		return
	}
	req.OfferID = strings.TrimSpace(req.OfferID)
	req.TSINID = strings.TrimSpace(req.TSINID)
	if req.OfferID == "" && req.TSINID == "" {
		jsonResponse(w, http.StatusBadRequest, map[string]any{"error": "offer_id or tsin_id is required"})
		return
	}
	payload := make(map[string]any)
	if req.SellingPrice != nil {
		payload["selling_price"] = *req.SellingPrice
	}
	if req.RRP != nil {
		jsonResponse(w, http.StatusBadRequest, map[string]any{"error": "软件已停止修改参考划线价（RRP），请移除该字段后重试"})
		return
	}
	if req.LeadtimeDays != nil {
		payload["leadtime_days"] = *req.LeadtimeDays
	}
	if req.Status != nil {
		payload["status"] = *req.Status
	}
	for k, v := range req.Extra {
		if k == "rrp" || k == "selling_price" {
			jsonResponse(w, http.StatusBadRequest, map[string]any{"error": "请使用实际售价字段改价，不支持附加售价或参考划线价"})
			return
		}
		payload[k] = v
	}

	if len(payload) > 0 {
		client := s.storeClient(w, r, store)
		if client == nil {
			return
		}
		var guard func() bool
		if req.SellingPrice != nil {
			var err error
			guard, err = s.manualPriceGuard(store.ID, client, req.OfferID, req.TSINID, *req.SellingPrice)
			if err != nil {
				jsonResponse(w, http.StatusBadRequest, map[string]any{"error": err.Error()})
				return
			}
		}
		offerID := req.OfferID
		if offerID == "" {
			var err error
			offerID, err = client.GetOfferIDByTSIN(req.TSINID)
			if err != nil {
				jsonResponse(w, http.StatusBadRequest, map[string]any{"success": false, "error": err.Error()})
				return
			}
		}
		if guard != nil {
			client = client.WithPriceGuard(guard)
		}
		if err := client.UpdateSingleOffer(offerID, payload); err != nil {
			if errors.Is(err, api.ErrPriceChanged) {
				jsonResponse(w, http.StatusConflict, map[string]string{"error": err.Error()})
				return
			}
			jsonResponse(w, http.StatusInternalServerError, map[string]any{"success": false, "error": err.Error()})
			return
		}
	}

	targetStoreID, targetStoreName := store.ID, store.Name
	cacheKey := strings.TrimSpace(req.TargetKey)
	if cacheKey == "" {
		cacheKey = req.TSINID
		if cacheKey == "" {
			cacheKey = req.OfferID
		}
	}

	if req.SellingPrice != nil && s.db != nil {
		if err := s.db.UpdateCachedOfferPrice(targetStoreID, cacheKey, *req.SellingPrice, 0); err != nil {
			jsonResponse(w, http.StatusInternalServerError, map[string]any{"success": false, "error": "平台参数已更新，但本地售价缓存保存失败: " + err.Error()})
			return
		}
	}

	if req.MinPrice != nil && s.db != nil {
		targetKey := strings.TrimSpace(req.TargetKey)
		if targetKey == "" {
			targetKey = s.db.FindTargetKeyByTSIN(targetStoreID, cacheKey)
			if targetKey == "" {
				targetKey = cacheKey
			}
		}
		if err := s.db.UpdateTargetMinPrice(targetStoreID, targetKey, *req.MinPrice); err != nil {
			jsonResponse(w, http.StatusInternalServerError, map[string]any{"success": false, "error": "防亏底价保存失败: " + err.Error()})
			return
		} else if s.eng != nil {
			s.eng.Log(fmt.Sprintf("🛡️ 商品已更新防亏底价为 R%d (商品: %s)", *req.MinPrice, cacheKey), "INFO", targetStoreID, targetStoreName)
		}
	}

	if s.eng != nil {
		s.eng.Log(fmt.Sprintf("📝 已更新商品 %s 参数", cacheKey), "INFO", targetStoreID, targetStoreName)
	}
	jsonResponse(w, http.StatusOK, map[string]any{"success": true, "message": "商品参数更新成功"})
}

func (s *Server) handleOfficialSales(w http.ResponseWriter, r *http.Request, store *db.Store) {
	if r.Method != http.MethodGet {
		http.Error(w, "Method not allowed", http.StatusMethodNotAllowed)
		return
	}
	page, _ := strconv.Atoi(r.URL.Query().Get("page"))
	pageSize, _ := strconv.Atoi(r.URL.Query().Get("page_size"))
	startDate := r.URL.Query().Get("start_date")
	endDate := r.URL.Query().Get("end_date")

	client := s.storeClient(w, r, store)
	if client == nil {
		return
	}
	res, err := client.GetSales(page, pageSize, startDate, endDate)
	if err != nil {
		jsonResponse(w, http.StatusInternalServerError, map[string]any{"success": false, "error": err.Error()})
		return
	}
	jsonResponse(w, http.StatusOK, res)
}

func (s *Server) handleOfficialSalesSummary(w http.ResponseWriter, r *http.Request, store *db.Store) {
	if r.Method != http.MethodGet {
		http.Error(w, "Method not allowed", http.StatusMethodNotAllowed)
		return
	}

	if store.ID == "all" {
		stores, err := s.db.GetStores()
		if err != nil || len(stores) == 0 {
			jsonResponse(w, http.StatusOK, []any{})
			return
		}

		type result struct {
			items []api.SalesSummaryItem
			err   error
		}
		ch := make(chan result, len(stores))
		var wg sync.WaitGroup

		for _, st := range stores {
			if st.Authorization == "" {
				continue
			}
			wg.Add(1)
			go func(store db.Store) {
				defer wg.Done()
				client := s.clientPool.GetOrCreate(store.ID, store.Authorization, store.ProxyURL).WithContext(r.Context())
				items, err := client.GetSalesSummary()
				ch <- result{items: items, err: err}
			}(st)
		}

		wg.Wait()
		close(ch)

		summaryMap := make(map[string]*api.SalesSummaryItem)
		orderList := []string{}

		for res := range ch {
			if res.err != nil || res.items == nil {
				continue
			}
			for _, item := range res.items {
				if _, exists := summaryMap[item.DateRange]; !exists {
					summaryMap[item.DateRange] = &api.SalesSummaryItem{
						DateRange: item.DateRange,
						Total:     0,
						Quantity:  0,
					}
					orderList = append(orderList, item.DateRange)
				}
				summaryMap[item.DateRange].Total += item.Total
				summaryMap[item.DateRange].Quantity += item.Quantity
			}
		}

		combined := make([]api.SalesSummaryItem, 0, len(orderList))
		for _, dr := range orderList {
			combined = append(combined, *summaryMap[dr])
		}
		jsonResponse(w, http.StatusOK, combined)
		return
	}

	client := s.storeClient(w, r, store)
	if client == nil {
		return
	}
	summary, err := client.GetSalesSummary()
	if err != nil {
		jsonResponse(w, http.StatusInternalServerError, map[string]any{"success": false, "error": err.Error()})
		return
	}
	jsonResponse(w, http.StatusOK, summary)
}

func (s *Server) handleOfficialSalesOrders(w http.ResponseWriter, r *http.Request, store *db.Store) {
	if r.Method != http.MethodGet {
		http.Error(w, "Method not allowed", http.StatusMethodNotAllowed)
		return
	}
	page, _ := strconv.Atoi(r.URL.Query().Get("page"))
	pageSize, _ := strconv.Atoi(r.URL.Query().Get("page_size"))
	startDate := r.URL.Query().Get("start_date")
	endDate := r.URL.Query().Get("end_date")

	if store.ID == "all" {
		stores, err := s.db.GetStores()
		if err != nil || len(stores) == 0 {
			jsonResponse(w, http.StatusOK, api.SalesOrdersResponse{})
			return
		}
		var combined api.SalesOrdersResponse
		var mu sync.Mutex
		var wg sync.WaitGroup
		for _, st := range stores {
			if st.Authorization == "" {
				continue
			}
			wg.Add(1)
			go func(store db.Store) {
				defer wg.Done()
				client := s.clientPool.GetOrCreate(store.ID, store.Authorization, store.ProxyURL).WithContext(r.Context())
				orders, err := client.GetSalesOrders(startDate, endDate, page, pageSize)
				if err == nil && orders != nil {
					mu.Lock()
					combined.PageSummary.Total += orders.PageSummary.Total
					for _, order := range orders.Orders {
						order.StoreID, order.StoreName = store.ID, store.Name
						combined.Orders = append(combined.Orders, order)
					}
					mu.Unlock()
				}
			}(st)
		}
		wg.Wait()
		combined.PageSummary.PageNumber = page
		combined.PageSummary.PageSize = pageSize
		jsonResponse(w, http.StatusOK, combined)
		return
	}

	client := s.storeClient(w, r, store)
	if client == nil {
		return
	}
	orders, err := client.GetSalesOrders(startDate, endDate, page, pageSize)
	if err != nil {
		jsonResponse(w, http.StatusInternalServerError, map[string]any{"success": false, "error": err.Error()})
		return
	}
	for i := range orders.Orders {
		orders.Orders[i].StoreID, orders.Orders[i].StoreName = store.ID, store.Name
	}
	jsonResponse(w, http.StatusOK, orders)
}

func (s *Server) handleOfficialCustomerInvoices(w http.ResponseWriter, r *http.Request, store *db.Store) {
	if r.Method != http.MethodGet {
		http.Error(w, "Method not allowed", http.StatusMethodNotAllowed)
		return
	}
	orderIDStr := r.URL.Query().Get("order_id")
	orderID, _ := strconv.ParseInt(orderIDStr, 10, 64)
	if orderID <= 0 {
		jsonResponse(w, http.StatusBadRequest, map[string]any{"error": "order_id is required"})
		return
	}
	client := s.storeClient(w, r, store)
	if client == nil {
		return
	}
	if r.URL.Query().Has("document_id") {
		documentID, err := strconv.ParseInt(r.URL.Query().Get("document_id"), 10, 64)
		if err != nil || documentID <= 0 {
			jsonResponse(w, http.StatusBadRequest, map[string]string{"error": "无效发票编号"})
			return
		}
		reader, err := client.OpenCustomerInvoice(orderID, documentID)
		if err != nil {
			jsonResponse(w, http.StatusBadGateway, map[string]string{"error": "下载发票失败"})
			return
		}
		defer reader.Close()
		w.Header().Set("Content-Type", "application/pdf")
		w.Header().Set("Content-Disposition", fmt.Sprintf("attachment; filename=invoice-%d-%d.pdf", orderID, documentID))
		_, _ = io.Copy(w, reader)
		return
	}
	invoices, err := client.GetCustomerInvoices(orderID)
	if err != nil {
		jsonResponse(w, http.StatusInternalServerError, map[string]any{"success": false, "error": err.Error()})
		return
	}
	jsonResponse(w, http.StatusOK, map[string]any{"documents": invoices})
}

func (s *Server) handleOfficialStockCounts(w http.ResponseWriter, r *http.Request, store *db.Store) {
	if r.Method != http.MethodGet {
		http.Error(w, "Method not allowed", http.StatusMethodNotAllowed)
		return
	}

	if store.ID == "all" {
		stores, err := s.db.GetStores()
		if err != nil || len(stores) == 0 {
			jsonResponse(w, http.StatusOK, api.StockCounts{})
			return
		}
		var combined api.StockCounts
		var mu sync.Mutex
		var wg sync.WaitGroup
		for _, st := range stores {
			if st.Authorization == "" {
				continue
			}
			wg.Add(1)
			go func(store db.Store) {
				defer wg.Done()
				client := s.clientPool.GetOrCreate(store.ID, store.Authorization, store.ProxyURL).WithContext(r.Context())
				counts, err := client.GetStockCounts()
				if err == nil && counts != nil {
					mu.Lock()
					combined.TotalStockCount += counts.TotalStockCount
					combined.UnbalancedStockCount += counts.UnbalancedStockCount
					mu.Unlock()
				}
			}(st)
		}
		wg.Wait()
		jsonResponse(w, http.StatusOK, combined)
		return
	}

	client := s.storeClient(w, r, store)
	if client == nil {
		return
	}
	res, err := client.GetStockCounts()
	if err != nil {
		jsonResponse(w, http.StatusInternalServerError, map[string]any{"success": false, "error": err.Error()})
		return
	}
	jsonResponse(w, http.StatusOK, res)
}

func (s *Server) handleOfficialStockHealth(w http.ResponseWriter, r *http.Request, store *db.Store) {
	if r.Method != http.MethodGet {
		http.Error(w, "Method not allowed", http.StatusMethodNotAllowed)
		return
	}

	if store.ID == "all" {
		stores, err := s.db.GetStores()
		if err != nil || len(stores) == 0 {
			jsonResponse(w, http.StatusOK, api.StockHealthStats{})
			return
		}
		var combined api.StockHealthStats
		var mu sync.Mutex
		var wg sync.WaitGroup
		for _, st := range stores {
			if st.Authorization == "" {
				continue
			}
			wg.Add(1)
			go func(store db.Store) {
				defer wg.Done()
				client := s.clientPool.GetOrCreate(store.ID, store.Authorization, store.ProxyURL).WithContext(r.Context())
				health, err := client.GetStockHealthStats()
				if err == nil && health != nil {
					mu.Lock()
					combined.StorageFeeEnabledOfferCount += health.StorageFeeEnabledOfferCount
					combined.RecommendedForReplenishmentOfferCount += health.RecommendedForReplenishmentOfferCount
					mu.Unlock()
				}
			}(st)
		}
		wg.Wait()
		jsonResponse(w, http.StatusOK, combined)
		return
	}

	client := s.storeClient(w, r, store)
	if client == nil {
		return
	}
	res, err := client.GetStockHealthStats()
	if err != nil {
		jsonResponse(w, http.StatusInternalServerError, map[string]any{"success": false, "error": err.Error()})
		return
	}
	jsonResponse(w, http.StatusOK, res)
}

func (s *Server) handleRepriceHistory(w http.ResponseWriter, r *http.Request, store *db.Store) {
	if r.Method != http.MethodGet {
		http.Error(w, "Method not allowed", http.StatusMethodNotAllowed)
		return
	}
	if s.db == nil {
		jsonResponse(w, http.StatusOK, []any{})
		return
	}
	storeID := store.ID
	limit, _ := strconv.Atoi(r.URL.Query().Get("limit"))
	if limit <= 0 {
		limit = 100
	}
	records, err := s.db.GetStoreRepriceHistory(storeID, limit)
	if err != nil {
		jsonResponse(w, http.StatusInternalServerError, map[string]any{"error": err.Error()})
		return
	}
	jsonResponse(w, http.StatusOK, records)
}

func (s *Server) handleFollowHistory(w http.ResponseWriter, r *http.Request, store *db.Store) {
	if r.Method != http.MethodGet {
		http.Error(w, "Method not allowed", http.StatusMethodNotAllowed)
		return
	}
	if s.db == nil {
		jsonResponse(w, http.StatusOK, []any{})
		return
	}
	storeID := store.ID
	limit, _ := strconv.Atoi(r.URL.Query().Get("limit"))
	if limit <= 0 {
		limit = 50
	}
	records, err := s.db.GetStoreFollowHistory(storeID, limit)
	if err != nil {
		jsonResponse(w, http.StatusInternalServerError, map[string]any{"error": err.Error()})
		return
	}
	jsonResponse(w, http.StatusOK, records)
}

func (s *Server) handleOfficialOfferSingle(w http.ResponseWriter, r *http.Request, store *db.Store) {
	if r.Method != http.MethodGet {
		http.Error(w, "Method not allowed", http.StatusMethodNotAllowed)
		return
	}
	identifier := strings.TrimSpace(r.URL.Query().Get("identifier"))
	if identifier == "" {
		jsonResponse(w, http.StatusBadRequest, map[string]any{"error": "identifier is required"})
		return
	}
	client := s.storeClient(w, r, store)
	if client == nil {
		return
	}
	res, err := client.GetOfficialSingleOffer(identifier)
	if err != nil {
		jsonResponse(w, http.StatusInternalServerError, map[string]any{"error": err.Error()})
		return
	}
	jsonResponse(w, http.StatusOK, res)
}

func (s *Server) handleOfficialOfferCreate(w http.ResponseWriter, r *http.Request, store *db.Store) {
	if r.Method != http.MethodPost {
		http.Error(w, "Method not allowed", http.StatusMethodNotAllowed)
		return
	}
	var req struct {
		Barcode       string `json:"barcode"`
		SKU           string `json:"sku"`
		SellingPrice  int    `json:"selling_price"`
		RRP           *int   `json:"rrp"`
		LeadtimeDays  int    `json:"leadtime_days"`
		LeadtimeStock []any  `json:"leadtime_stock"`
	}
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
		jsonResponse(w, http.StatusBadRequest, map[string]any{"error": "Invalid request body"})
		return
	}
	if req.Barcode == "" || req.SellingPrice <= 0 {
		jsonResponse(w, http.StatusBadRequest, map[string]any{"error": "barcode and valid selling_price are required"})
		return
	}
	payload := map[string]any{
		"selling_price": req.SellingPrice,
	}
	if req.SKU != "" {
		payload["sku"] = req.SKU
	}
	if req.RRP != nil {
		jsonResponse(w, http.StatusBadRequest, map[string]any{"error": "软件已停止填写参考划线价（RRP），请移除该字段后重试"})
		return
	}
	if req.LeadtimeDays != 0 {
		payload["leadtime_days"] = req.LeadtimeDays
	}
	if len(req.LeadtimeStock) > 0 {
		payload["leadtime_stock"] = req.LeadtimeStock
	}

	client := s.storeClient(w, r, store)
	if client == nil {
		return
	}
	res, err := client.CreateOfficialSingleOffer(req.Barcode, payload)
	if err != nil {
		jsonResponse(w, http.StatusInternalServerError, map[string]any{"success": false, "error": err.Error()})
		return
	}
	jsonResponse(w, http.StatusOK, map[string]any{"success": true, "result": res})
}

func (s *Server) handleOfficialOfferStatus(w http.ResponseWriter, r *http.Request, store *db.Store) {
	if r.Method != http.MethodPost {
		http.Error(w, "Method not allowed", http.StatusMethodNotAllowed)
		return
	}
	var req struct {
		Identifier string `json:"identifier"`
		Action     string `json:"action"` // "Disable" or "Re-enable"
	}
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
		jsonResponse(w, http.StatusBadRequest, map[string]any{"error": "Invalid request body"})
		return
	}
	if req.Identifier == "" || (req.Action != "Disable" && req.Action != "Re-enable") {
		jsonResponse(w, http.StatusBadRequest, map[string]any{"error": "Valid identifier and action ('Disable' or 'Re-enable') required"})
		return
	}

	client := s.storeClient(w, r, store)
	if client == nil {
		return
	}
	if err := client.UpdateOfficialOfferStatus(req.Identifier, req.Action); err != nil {
		jsonResponse(w, http.StatusInternalServerError, map[string]any{"success": false, "error": err.Error()})
		return
	}
	jsonResponse(w, http.StatusOK, map[string]any{"success": true, "identifier": req.Identifier, "action": req.Action})
}

func (s *Server) handleOfficialOfferBatch(w http.ResponseWriter, r *http.Request, store *db.Store) {
	if r.Method != http.MethodPost {
		http.Error(w, "Method not allowed", http.StatusMethodNotAllowed)
		return
	}
	var req struct {
		Offers     []any  `json:"offers"`
		ActionType string `json:"action_type"`
	}
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
		jsonResponse(w, http.StatusBadRequest, map[string]any{"error": "Invalid request body"})
		return
	}
	for _, item := range req.Offers {
		if fields, ok := item.(map[string]any); ok {
			if owner, exists := fields["store_id"]; exists && owner != store.ID {
				storeError(w, db.ErrStoreID)
				return
			}
		}
	}
	if len(req.Offers) == 0 {
		jsonResponse(w, http.StatusBadRequest, map[string]any{"error": "offers array cannot be empty"})
		return
	}

	client := s.storeClient(w, r, store)
	if client == nil {
		return
	}
	for _, offer := range req.Offers {
		if fields, ok := offer.(map[string]any); ok {
			if _, exists := fields["rrp"]; exists {
				jsonResponse(w, http.StatusBadRequest, map[string]any{"error": "软件已停止修改参考划线价（RRP），请从批量数据中移除该字段"})
				return
			}
		}
	}

	res, err := client.CreateOfficialBatch(req.Offers)
	if err != nil {
		jsonResponse(w, http.StatusInternalServerError, map[string]any{"success": false, "error": err.Error()})
		return
	}

	// Extract batch_id and status to store in SQLite
	batchID := ""
	status := "Pending"
	if bid, ok := res["batch_id"]; ok {
		batchID = fmt.Sprintf("%v", bid)
	}
	if st, ok := res["status"].(map[string]any); ok {
		if desc, ok := st["description"].(string); ok {
			status = desc
		}
	}
	if s.db != nil && batchID != "" {
		actionType := req.ActionType
		if actionType == "" {
			actionType = "batch_update"
		}
		_ = s.db.RecordStoreBatchJob(store.ID, batchID, actionType, len(req.Offers), status)
	}

	jsonResponse(w, http.StatusOK, res)
}

func (s *Server) handleOfficialBatchStatus(w http.ResponseWriter, r *http.Request, store *db.Store) {
	if r.Method != http.MethodGet {
		http.Error(w, "Method not allowed", http.StatusMethodNotAllowed)
		return
	}
	batchID := strings.TrimSpace(r.URL.Query().Get("batch_id"))
	if batchID == "" {
		jsonResponse(w, http.StatusBadRequest, map[string]any{"error": "batch_id is required"})
		return
	}

	client := s.storeClient(w, r, store)
	if client == nil {
		return
	}
	res, err := client.GetOfficialBatch(batchID)
	if err != nil {
		jsonResponse(w, http.StatusInternalServerError, map[string]any{"error": err.Error()})
		return
	}

	// Takealot Swagger V2OfferBatch returns singular "result"; normalize both keys
	// so existing UI views and new callers read batch item outcomes consistently.
	items := res["result"]
	if items == nil {
		items = res["results"]
	}
	if items != nil {
		res["result"] = items
		res["results"] = items
	}

	// Update SQLite if db exists
	if s.db != nil {
		status := "Unknown"
		if st, ok := res["status"].(map[string]any); ok {
			if desc, ok := st["description"].(string); ok {
				status = desc
			}
		}
		summaryBytes, _ := json.Marshal(items)
		_ = s.db.UpdateStoreBatchJob(store.ID, batchID, status, string(summaryBytes))
	}

	jsonResponse(w, http.StatusOK, res)
}

func (s *Server) handleOfficialBatchList(w http.ResponseWriter, r *http.Request, store *db.Store) {
	if r.Method != http.MethodGet {
		http.Error(w, "Method not allowed", http.StatusMethodNotAllowed)
		return
	}
	if s.db == nil {
		jsonResponse(w, http.StatusOK, []any{})
		return
	}
	limit, _ := strconv.Atoi(r.URL.Query().Get("limit"))
	if limit <= 0 {
		limit = 50
	}
	storeID := store.ID
	records, err := s.db.GetStoreBatchJobs(storeID, limit)
	if err != nil {
		jsonResponse(w, http.StatusInternalServerError, map[string]any{"error": err.Error()})
		return
	}
	jsonResponse(w, http.StatusOK, records)
}

// ----------------------------------------------------
// Fulfillment & Shipments 模块 Handlers
// ----------------------------------------------------

type LeadtimeOrderItem struct {
	ID               int64   `json:"id"`
	OrderID          int64   `json:"order_id"`
	OrderItemID      int64   `json:"order_item_id"`
	OrderDate        string  `json:"order_date"`
	DueDate          string  `json:"due_date"`
	RemainingSeconds int64   `json:"remaining_seconds"`
	CountdownStr     string  `json:"countdown_str"`
	IsOverdue        bool    `json:"is_overdue"`
	ImageURL         string  `json:"image_url"`
	Title            string  `json:"title"`
	SellingPrice     float64 `json:"selling_price"`
	ActualWeight     float64 `json:"actual_weight"`
	VolumetricWeight float64 `json:"volumetric_weight"`
	WeighStatus      string  `json:"weigh_status"` // "pending", "done"
	SKU              string  `json:"sku"`
	StoreName        string  `json:"store_name"`
	TSIN             string  `json:"tsin"`
	OfferID          string  `json:"offer_id"`
	DC               string  `json:"dc"`
	LeadtimeStock    int     `json:"leadtime_stock"`
	DemandQty        int     `json:"demand_qty"`
	ShipQty          int     `json:"ship_qty"`
	Status           string  `json:"status"`
}

func formatRemainingCountdown(due time.Time, now time.Time) (int64, string, bool) {
	diff := int64(due.Sub(now).Seconds())
	if diff <= 0 {
		absSec := -diff
		h := absSec / 3600
		m := (absSec % 3600) / 60
		return diff, fmt.Sprintf("已逾期 %d小时%d分", h, m), true
	}
	days := diff / 86400
	rem := diff % 86400
	hours := rem / 3600
	rem = rem % 3600
	mins := rem / 60
	secs := rem % 60

	if days > 0 {
		return diff, fmt.Sprintf("剩余 %d天%d小时%d分%d秒", days, hours, mins, secs), false
	}
	return diff, fmt.Sprintf("剩余 %d小时%d分%d秒", hours, mins, secs), false
}

func (s *Server) handleLeadtimeOrders(w http.ResponseWriter, r *http.Request, store *db.Store) {
	if r.Method != http.MethodGet {
		http.Error(w, "Method not allowed", http.StatusMethodNotAllowed)
		return
	}

	now := time.Now()
	resultItems := []LeadtimeOrderItem{}

	// 1. 尝试从 Takealot 官方 API 获取销售订单
	client := s.storeClient(w, r, store)
	if client == nil {
		return
	}
	startDate := now.AddDate(0, 0, -14).Format("2006-01-02")
	endDate := now.Format("2006-01-02")
	salesResp, err := client.GetSales(1, 100, startDate, endDate)
	if err != nil {
		jsonResponse(w, http.StatusBadGateway, map[string]string{"error": err.Error()})
		return
	}
	if salesResp != nil && len(salesResp.Sales) > 0 {
		// 加载本地商品缓存，补充图片与提前库存
		storeID := store.ID
		cachedOffers, _ := s.db.LoadStoreCachedOffers(storeID)
		cacheMap := make(map[string]db.CachedOffer)
		for _, co := range cachedOffers {
			cacheMap[co.TSINID] = co
		}

		for idx, item := range salesResp.Sales {
			tsinStr := fmt.Sprintf("%d", item.TSIN)
			co := cacheMap[tsinStr]

			// 计算交货期到期日（下单日 + 48小时）
			orderTime, tErr := time.Parse("2006-01-02 15:04:05", item.OrderDate)
			if tErr != nil {
				orderTime = now.Add(-12 * time.Hour)
			}
			dueTime := orderTime.Add(48 * time.Hour)
			remSec, countdown, isOverdue := formatRemainingCountdown(dueTime, now)

			img := co.ImageURL
			stock := co.Stock

			dc := item.DC
			if dc == "" {
				dc = "JHB"
			}

			resultItems = append(resultItems, LeadtimeOrderItem{
				ID:               int64(idx + 1),
				OrderID:          item.OrderID,
				OrderItemID:      item.OrderItemID,
				OrderDate:        item.OrderDate,
				DueDate:          dueTime.Format("02 Jan 2006"),
				RemainingSeconds: remSec,
				CountdownStr:     countdown,
				IsOverdue:        isOverdue,
				ImageURL:         img,
				Title:            item.ProductTitle,
				SellingPrice:     item.SellingPrice,
				WeighStatus:      "pending",
				SKU:              item.SKU,
				StoreName:        store.Name,
				TSIN:             tsinStr,
				OfferID:          fmt.Sprintf("%d", item.OfferID),
				DC:               dc,
				LeadtimeStock:    stock,
				DemandQty:        1,
				ShipQty:          1,
				Status:           item.SaleStatus,
			})
		}
	}

	jsonResponse(w, http.StatusOK, map[string]any{
		"total": len(resultItems),
		"items": resultItems,
	})
}

func (s *Server) handleShipments(w http.ResponseWriter, r *http.Request, store *db.Store) {
	if r.Method != http.MethodGet {
		http.Error(w, "Method not allowed", http.StatusMethodNotAllowed)
		return
	}
	if s.db == nil {
		jsonResponse(w, http.StatusOK, []any{})
		return
	}

	storeID := store.ID
	status := strings.TrimSpace(r.URL.Query().Get("status"))
	list, err := s.db.GetStoreShipments(storeID, status)
	if err != nil {
		jsonResponse(w, http.StatusInternalServerError, map[string]any{"error": err.Error()})
		return
	}

	jsonResponse(w, http.StatusOK, list)
}

func (s *Server) handleShipmentCreate(w http.ResponseWriter, r *http.Request, store *db.Store) {
	if r.Method != http.MethodPost {
		http.Error(w, "Method not allowed", http.StatusMethodNotAllowed)
		return
	}
	if s.db == nil {
		jsonResponse(w, http.StatusInternalServerError, map[string]any{"error": "db not initialized"})
		return
	}

	var req struct {
		ShipmentNumber string                  `json:"shipment_number"`
		DestinationDC  string                  `json:"destination_dc"`
		Notes          string                  `json:"notes"`
		Status         string                  `json:"status"`
		Items          []db.ShipmentItemRecord `json:"items"`
	}
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
		jsonResponse(w, http.StatusBadRequest, map[string]any{"error": "Invalid request body"})
		return
	}

	if req.ShipmentNumber == "" {
		dc := req.DestinationDC
		if dc == "" {
			dc = "JHB"
		}
		req.ShipmentNumber = fmt.Sprintf("SH-%s-%d", dc, time.Now().UnixNano())
	}
	if req.Status == "" {
		req.Status = "draft"
	}

	storeID := store.ID
	shipment, err := s.db.CreateStoreShipment(storeID, req.ShipmentNumber, req.Status, req.DestinationDC, req.Notes, req.Items)
	if err != nil {
		jsonResponse(w, http.StatusInternalServerError, map[string]any{"error": err.Error()})
		return
	}

	jsonResponse(w, http.StatusOK, shipment)
}

func (s *Server) handleShipmentUpdateStatus(w http.ResponseWriter, r *http.Request, store *db.Store) {
	if r.Method != http.MethodPost {
		http.Error(w, "Method not allowed", http.StatusMethodNotAllowed)
		return
	}
	var req struct {
		ID     int64  `json:"id"`
		Status string `json:"status"`
	}
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
		jsonResponse(w, http.StatusBadRequest, map[string]any{"error": "Invalid request body"})
		return
	}
	if err := s.db.UpdateShipmentStatus(store.ID, req.ID, req.Status); err != nil {
		storeError(w, err)
		return
	}
	jsonResponse(w, http.StatusOK, map[string]any{"success": true})
}

func (s *Server) handleShipmentDelete(w http.ResponseWriter, r *http.Request, store *db.Store) {
	if r.Method != http.MethodDelete && r.Method != http.MethodPost {
		http.Error(w, "Method not allowed", http.StatusMethodNotAllowed)
		return
	}
	var req struct {
		ID int64 `json:"id"`
	}
	_ = json.NewDecoder(r.Body).Decode(&req)
	if req.ID == 0 {
		idStr := r.URL.Query().Get("id")
		req.ID, _ = strconv.ParseInt(idStr, 10, 64)
	}
	if req.ID == 0 {
		jsonResponse(w, http.StatusBadRequest, map[string]any{"error": "id is required"})
		return
	}
	if err := s.db.DeleteShipment(store.ID, req.ID); err != nil {
		storeError(w, err)
		return
	}
	jsonResponse(w, http.StatusOK, map[string]any{"success": true})
}

func (s *Server) handleShipmentItemUpdate(w http.ResponseWriter, r *http.Request, store *db.Store) {
	if r.Method != http.MethodPost {
		http.Error(w, "Method not allowed", http.StatusMethodNotAllowed)
		return
	}
	var req struct {
		ItemID           int64   `json:"item_id"`
		ShipQty          int     `json:"ship_qty"`
		LeadtimeStock    int     `json:"leadtime_stock"`
		ActualWeight     float64 `json:"actual_weight"`
		VolumetricWeight float64 `json:"volumetric_weight"`
		WeighStatus      string  `json:"weigh_status"`
	}
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
		jsonResponse(w, http.StatusBadRequest, map[string]any{"error": "Invalid body"})
		return
	}
	if err := s.db.UpdateShipmentItem(store.ID, req.ItemID, req.ShipQty, req.LeadtimeStock, req.ActualWeight, req.VolumetricWeight, req.WeighStatus); err != nil {
		storeError(w, err)
		return
	}
	jsonResponse(w, http.StatusOK, map[string]any{"success": true})
}

func (s *Server) handleOfferQuickUpdate(w http.ResponseWriter, r *http.Request, store *db.Store) {
	if r.Method != http.MethodPost {
		http.Error(w, "Method not allowed", http.StatusMethodNotAllowed)
		return
	}
	var req struct {
		OfferID       string  `json:"offer_id"`
		TSIN          string  `json:"tsin"`
		SellingPrice  int     `json:"selling_price"`
		RRP           *int    `json:"rrp"`
		WeightKg      float64 `json:"weight_kg"`
		LeadtimeStock int     `json:"leadtime_stock"`
		MinPrice      *int    `json:"min_price,omitempty"`
		TargetKey     string  `json:"target_key,omitempty"`
	}
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
		jsonResponse(w, http.StatusBadRequest, map[string]any{"error": "Invalid body"})
		return
	}

	if req.RRP != nil {
		jsonResponse(w, http.StatusBadRequest, map[string]any{"error": "软件已停止修改参考划线价（RRP），请移除该字段后重试"})
		return
	}

	targetOfferID := strings.TrimSpace(req.OfferID)
	if targetOfferID == "" {
		targetOfferID = strings.TrimSpace(req.TSIN)
	}
	if targetOfferID == "" {
		jsonResponse(w, http.StatusBadRequest, map[string]any{"error": "offer_id or tsin is required"})
		return
	}

	storeID, storeName := store.ID, store.Name
	var client *api.Client
	if req.SellingPrice > 0 || req.WeightKg > 0 || req.LeadtimeStock > 0 {
		client = s.storeClient(w, r, store)
		if client == nil {
			return
		}
	}

	cacheKey := strings.TrimSpace(req.TSIN)
	if cacheKey == "" {
		cacheKey = targetOfferID
	}
	if client != nil && strings.TrimSpace(req.OfferID) == "" {
		var err error
		targetOfferID, err = client.GetOfferIDByTSIN(cacheKey)
		if err != nil {
			jsonResponse(w, http.StatusBadRequest, map[string]string{"error": err.Error()})
			return
		}
	}
	if req.SellingPrice < 0 {
		jsonResponse(w, http.StatusBadRequest, map[string]any{"error": "实际售价必须是大于 0 的整数"})
		return
	}
	if req.SellingPrice > 0 {
		guard, err := s.manualPriceGuard(storeID, client, targetOfferID, req.TSIN, req.SellingPrice)
		if err != nil {
			jsonResponse(w, http.StatusBadRequest, map[string]any{"error": err.Error()})
			return
		}
		if err := client.UpdateOfferPriceIfCurrent(targetOfferID, req.SellingPrice, guard); err != nil {
			if errors.Is(err, api.ErrPriceChanged) {
				jsonResponse(w, http.StatusConflict, map[string]string{"error": err.Error()})
				return
			}
			jsonResponse(w, http.StatusBadGateway, map[string]string{"error": err.Error()})
			return
		}
		_ = s.db.UpdateCachedOfferPrice(storeID, cacheKey, req.SellingPrice, 0)
	}

	// 2. Only an explicitly supplied floor may update protection; never derive it from selling price.
	if req.MinPrice != nil && s.db != nil {
		targetKey := strings.TrimSpace(req.TargetKey)
		if targetKey == "" {
			targetKey = s.db.FindTargetKeyByTSIN(storeID, cacheKey)
			if targetKey == "" {
				targetKey = cacheKey
			}
		}
		if err := s.db.UpdateTargetMinPrice(storeID, targetKey, *req.MinPrice); err != nil {
			s.eng.Log(fmt.Sprintf("⚠️ 更新底价失败 (TSIN: %s, Key: %s): %v", targetOfferID, targetKey, err), "WARN", storeID, storeName)
		} else {
			s.eng.Log(fmt.Sprintf("🛡️ 商品已更新防亏底价为 R%d (TSIN: %s)", *req.MinPrice, targetOfferID), "INFO", storeID, storeName)
		}
	}

	// 2. 如果有改重或改提前库存，通过官方 PATCH /v2/offers/offer/{id} 更新
	if req.WeightKg > 0 || req.LeadtimeStock > 0 {
		payload := make(map[string]any)
		if req.WeightKg > 0 {
			payload["package_weight"] = req.WeightKg
		}
		if req.LeadtimeStock > 0 {
			payload["leadtime_stock"] = req.LeadtimeStock
		}
		if err := client.UpdateSingleOffer(targetOfferID, payload); err != nil {
			jsonResponse(w, http.StatusBadGateway, map[string]string{"error": err.Error()})
			return
		}
	}

	jsonResponse(w, http.StatusOK, map[string]any{
		"success": true,
		"message": "更新已生效并成功同步至 Takealot",
	})
}

func (s *Server) handleBookings(w http.ResponseWriter, r *http.Request, store *db.Store) {
	if r.Method != http.MethodGet {
		http.Error(w, "Method not allowed", http.StatusMethodNotAllowed)
		return
	}
	if s.db == nil {
		jsonResponse(w, http.StatusOK, []any{})
		return
	}
	storeID := store.ID
	list, err := s.db.GetStoreBookings(storeID)
	if err != nil {
		jsonResponse(w, http.StatusInternalServerError, map[string]any{"error": err.Error()})
		return
	}

	jsonResponse(w, http.StatusOK, list)
}

func (s *Server) handleBookingCreate(w http.ResponseWriter, r *http.Request, store *db.Store) {
	if r.Method != http.MethodPost {
		http.Error(w, "Method not allowed", http.StatusMethodNotAllowed)
		return
	}
	var req struct {
		ShipmentID  int64  `json:"shipment_id"`
		DC          string `json:"dc"`
		BookingDate string `json:"booking_date"`
		TimeSlot    string `json:"time_slot"`
		Carrier     string `json:"carrier"`
		VehicleReg  string `json:"vehicle_reg"`
		Notes       string `json:"notes"`
	}
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
		jsonResponse(w, http.StatusBadRequest, map[string]any{"error": "Invalid body"})
		return
	}
	if req.DC == "" {
		req.DC = "JHB"
	}
	if req.BookingDate == "" {
		req.BookingDate = time.Now().Add(24 * time.Hour).Format("2006-01-02")
	}

	storeID := store.ID
	b, err := s.db.CreateStoreBooking(storeID, req.ShipmentID, req.DC, req.BookingDate, req.TimeSlot, req.Carrier, req.VehicleReg, req.Notes)
	if err != nil {
		storeError(w, err)
		return
	}
	jsonResponse(w, http.StatusOK, b)
}

func (s *Server) handleBookingStatus(w http.ResponseWriter, r *http.Request, store *db.Store) {
	if r.Method != http.MethodPost {
		http.Error(w, "Method not allowed", http.StatusMethodNotAllowed)
		return
	}
	var req struct {
		ID     int64  `json:"id"`
		Status string `json:"status"`
	}
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
		jsonResponse(w, http.StatusBadRequest, map[string]any{"error": "Invalid body"})
		return
	}
	if err := s.db.UpdateBookingStatus(store.ID, req.ID, req.Status); err != nil {
		storeError(w, err)
		return
	}
	jsonResponse(w, http.StatusOK, map[string]any{"success": true})
}

func (s *Server) handleBookingDelete(w http.ResponseWriter, r *http.Request, store *db.Store) {
	if r.Method != http.MethodDelete && r.Method != http.MethodPost {
		http.Error(w, "Method not allowed", http.StatusMethodNotAllowed)
		return
	}
	var req struct {
		ID int64 `json:"id"`
	}
	_ = json.NewDecoder(r.Body).Decode(&req)
	if req.ID == 0 {
		idStr := r.URL.Query().Get("id")
		req.ID, _ = strconv.ParseInt(idStr, 10, 64)
	}
	if req.ID == 0 {
		jsonResponse(w, http.StatusBadRequest, map[string]any{"error": "id is required"})
		return
	}
	if err := s.db.DeleteBooking(store.ID, req.ID); err != nil {
		storeError(w, err)
		return
	}
	jsonResponse(w, http.StatusOK, map[string]any{"success": true})
}

// ----------------------------------------------------
// 多店铺管理 (Stores Management Handlers)
// ----------------------------------------------------

func (s *Server) handleStoreTest(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodPost {
		http.Error(w, "Method not allowed", http.StatusMethodNotAllowed)
		return
	}
	var req struct {
		Authorization string `json:"authorization"`
		ProxyURL      string `json:"proxy_url"`
	}
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
		jsonResponse(w, http.StatusBadRequest, map[string]any{"error": err.Error()})
		return
	}
	if req.Authorization == "" {
		jsonResponse(w, http.StatusBadRequest, map[string]any{"error": "Authorization 不能为空"})
		return
	}
	tempClient := api.NewClient(req.Authorization, req.ProxyURL)
	res := tempClient.TestConnection()
	displayName := ""
	if res.Success {
		if seller, err := tempClient.GetSellerInfo(); err == nil && seller != nil {
			displayName = seller.DisplayName
		}
	}
	jsonResponse(w, http.StatusOK, map[string]any{
		"success":      res.Success,
		"message":      res.Message,
		"display_name": displayName,
		"total_offers": res.TotalOffers,
	})
}

func (s *Server) handleStoreSync(w http.ResponseWriter, r *http.Request, store *db.Store) {
	if r.Method != http.MethodPost {
		http.Error(w, "Method not allowed", http.StatusMethodNotAllowed)
		return
	}
	if strings.TrimSpace(store.Authorization) == "" {
		jsonResponse(w, http.StatusBadRequest, map[string]string{"error": "请先配置店铺 API 授权"})
		return
	}
	client := s.clientPool.GetOrCreate(store.ID, store.Authorization, store.ProxyURL).WithContext(r.Context())
	seller, err := client.GetSellerInfo()
	if err != nil || seller == nil || seller.DisplayName == "" {
		jsonResponse(w, http.StatusBadRequest, map[string]any{"error": "无法从 Takealot 获取店铺信息，请检查授权凭证"})
		return
	}
	if err := s.db.SetSellerName(store.ID, store.Authorization, seller.DisplayName); err != nil {
		jsonResponse(w, http.StatusInternalServerError, map[string]string{"error": "无法保存官方店铺名称"})
		return
	}
	s.eng.Log(fmt.Sprintf("🔄 店铺 [%s] 已同步官方名称 [%s]", store.Name, seller.DisplayName), "SUCCESS", store.ID, store.Name)
	jsonResponse(w, http.StatusOK, map[string]any{
		"success": true,
		"name":    seller.DisplayName,
	})
}
