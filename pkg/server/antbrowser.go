package server

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"time"

	"takealot/pkg/antbrowser"
	"takealot/pkg/db"
)

func (s *Server) SetAntBrowser(mgr *antbrowser.Manager)          { s.antBrowser = mgr }
func (s *Server) SetAntBrowserTransport(t *antbrowser.Transport) { s.antTransport = t }
func (s *Server) SetLocalURL(localURL string)                    { s.localURL = localURL }

func storeToAntRef(st db.Store) antbrowser.StoreRef {
	return antbrowser.StoreRef{
		ID:            st.ID,
		Name:          st.Name,
		Group:         st.Group,
		ProxyURL:      st.ProxyURL,
		ProxyNodeID:   st.ProxyNodeID,
		AntProfileID:  st.AntProfileID,
		AntLaunchCode: st.AntLaunchCode,
	}
}

func storesToAntRefs(stores []db.Store) []antbrowser.StoreRef {
	refs := make([]antbrowser.StoreRef, 0, len(stores))
	for _, st := range stores {
		refs = append(refs, storeToAntRef(st))
	}
	return refs
}

func (s *Server) handleAntBrowserConfig(w http.ResponseWriter, r *http.Request) {
	w.Header().Set("Cache-Control", "no-store")
	if s.antBrowser == nil {
		jsonResponse(w, http.StatusServiceUnavailable, map[string]string{"error": "指纹浏览器服务未就绪"})
		return
	}
	switch r.Method {
	case http.MethodGet:
		jsonResponse(w, http.StatusOK, map[string]any{
			"success": true,
			"config":  s.antBrowser.PublicConfig(),
		})
	case http.MethodPut:
		r.Body = http.MaxBytesReader(w, r.Body, 8192)
		var patch antbrowser.ConfigPatch
		dec := json.NewDecoder(r.Body)
		dec.DisallowUnknownFields()
		if err := dec.Decode(&patch); err != nil {
			jsonResponse(w, http.StatusBadRequest, map[string]string{"error": "指纹浏览器配置格式错误"})
			return
		}
		updated, err := s.antBrowser.UpdateConfig(patch)
		if err != nil {
			jsonResponse(w, http.StatusBadRequest, map[string]string{"error": err.Error()})
			return
		}
		jsonResponse(w, http.StatusOK, map[string]any{
			"success": true,
			"config":  updated,
		})
	default:
		http.Error(w, "Method not allowed", http.StatusMethodNotAllowed)
	}
}

func (s *Server) handleAntBrowserTest(w http.ResponseWriter, r *http.Request) {
	w.Header().Set("Cache-Control", "no-store")
	if r.Method != http.MethodPost {
		http.Error(w, "Method not allowed", http.StatusMethodNotAllowed)
		return
	}
	if s.antBrowser == nil {
		jsonResponse(w, http.StatusServiceUnavailable, map[string]string{"error": "指纹浏览器服务未就绪"})
		return
	}
	var override *antbrowser.ConfigPatch
	if r.Body != nil {
		r.Body = http.MaxBytesReader(w, r.Body, 8192)
		var patch antbrowser.ConfigPatch
		dec := json.NewDecoder(r.Body)
		dec.DisallowUnknownFields()
		err := dec.Decode(&patch)
		if err != nil && !errors.Is(err, io.EOF) {
			jsonResponse(w, http.StatusBadRequest, map[string]string{"error": "检测参数格式错误"})
			return
		}
		if err == nil {
			override = &patch
		}
	}
	ctx, cancel := context.WithTimeout(r.Context(), 10*time.Second)
	defer cancel()
	result := s.antBrowser.TestConnection(ctx, override)
	jsonResponse(w, http.StatusOK, result)
}

func (s *Server) handleAntBrowserStatus(w http.ResponseWriter, r *http.Request) {
	w.Header().Set("Cache-Control", "no-store")
	if r.Method != http.MethodGet {
		http.Error(w, "Method not allowed", http.StatusMethodNotAllowed)
		return
	}
	if s.antBrowser == nil {
		jsonResponse(w, http.StatusServiceUnavailable, map[string]string{"error": "指纹浏览器服务未就绪"})
		return
	}
	stores := []db.Store{}
	if s.db != nil {
		list, err := s.db.GetStores()
		if err != nil {
			storeError(w, err)
			return
		}
		stores = list
	}
	ctx, cancel := context.WithTimeout(r.Context(), 10*time.Second)
	defer cancel()
	snapshot := s.antBrowser.Statuses(ctx, storesToAntRefs(stores))
	if s.antTransport != nil {
		for storeID, state := range s.antTransport.VerificationStates() {
			if st, ok := snapshot.Stores[storeID]; ok {
				st.NeedsVerification = state.NeedsVerification
				st.VerificationMessage = state.Message
				snapshot.Stores[storeID] = st
			}
		}
	}
	jsonResponse(w, http.StatusOK, snapshot)
}

func (s *Server) handleAntBrowserLaunch(w http.ResponseWriter, r *http.Request, store *db.Store) {
	w.Header().Set("Cache-Control", "no-store")
	if r.Method != http.MethodPost {
		http.Error(w, "Method not allowed", http.StatusMethodNotAllowed)
		return
	}
	if s.antBrowser == nil || s.db == nil {
		jsonResponse(w, http.StatusServiceUnavailable, map[string]string{"error": "指纹浏览器服务未就绪"})
		return
	}
	var payload struct {
		Target string `json:"target"`
	}
	if r.Body != nil {
		r.Body = http.MaxBytesReader(w, r.Body, 4096)
		dec := json.NewDecoder(r.Body)
		dec.DisallowUnknownFields()
		if err := dec.Decode(&payload); err != nil && !errors.Is(err, io.EOF) {
			jsonResponse(w, http.StatusBadRequest, map[string]string{"error": "启动参数格式错误"})
			return
		}
	}
	ctx, cancel := context.WithTimeout(r.Context(), 45*time.Second)
	defer cancel()
	result, err := s.antBrowser.LaunchStore(ctx, storeToAntRef(*store), s.localURL, payload.Target, s.db.SetStoreAntBrowserBinding)
	if err != nil {
		status := http.StatusBadGateway
		if errors.Is(err, db.ErrAntProfileBound) {
			status = http.StatusConflict
		}
		jsonResponse(w, status, map[string]string{"error": err.Error()})
		return
	}
	if s.eng != nil {
		s.eng.Log(fmt.Sprintf("🌐 已启动店铺 [%s] 的独立指纹浏览器实例 (%s)", store.Name, result.LaunchCode), "SUCCESS", store.ID, store.Name)
	}
	jsonResponse(w, http.StatusOK, map[string]any{
		"success": true,
		"result":  result,
	})
}

func (s *Server) handleAntBrowserStop(w http.ResponseWriter, r *http.Request, store *db.Store) {
	w.Header().Set("Cache-Control", "no-store")
	if r.Method != http.MethodPost {
		http.Error(w, "Method not allowed", http.StatusMethodNotAllowed)
		return
	}
	if s.antBrowser == nil {
		jsonResponse(w, http.StatusServiceUnavailable, map[string]string{"error": "指纹浏览器服务未就绪"})
		return
	}
	ctx, cancel := context.WithTimeout(r.Context(), 20*time.Second)
	defer cancel()
	if err := s.antBrowser.StopStore(ctx, storeToAntRef(*store)); err != nil {
		jsonResponse(w, http.StatusBadGateway, map[string]string{"error": err.Error()})
		return
	}
	if s.antTransport != nil {
		s.antTransport.ResetStore(store.ID)
	}
	if s.eng != nil {
		s.eng.Log(fmt.Sprintf("🛑 已停止店铺 [%s] 的指纹浏览器实例", store.Name), "INFO", store.ID, store.Name)
	}
	jsonResponse(w, http.StatusOK, map[string]any{
		"success": true,
		"message": "已停止指纹浏览器实例",
	})
}

func (s *Server) handleAntBrowserVerify(w http.ResponseWriter, r *http.Request, store *db.Store) {
	w.Header().Set("Cache-Control", "no-store")
	if r.Method != http.MethodPost {
		http.Error(w, "Method not allowed", http.StatusMethodNotAllowed)
		return
	}
	if s.antTransport == nil {
		jsonResponse(w, http.StatusServiceUnavailable, map[string]string{"error": "指纹浏览器请求通道未就绪"})
		return
	}
	ctx, cancel := context.WithTimeout(r.Context(), 65*time.Second)
	defer cancel()
	if err := s.antTransport.VerifyStore(ctx, store.ID, store.Authorization); err != nil {
		jsonResponse(w, http.StatusBadGateway, map[string]string{"error": err.Error()})
		return
	}
	if s.eng != nil {
		s.eng.Log(fmt.Sprintf("✅ 店铺 [%s] 指纹浏览器会话验证通过，接口通道已恢复", store.Name), "SUCCESS", store.ID, store.Name)
	}
	jsonResponse(w, http.StatusOK, map[string]any{
		"success": true,
		"message": "指纹浏览器卖家接口与商品接口均已验证通过",
	})
}

func (s *Server) handleAntBrowserKernel(w http.ResponseWriter, r *http.Request) {
	w.Header().Set("Cache-Control", "no-store")
	if r.Method != http.MethodGet {
		http.Error(w, "Method not allowed", http.StatusMethodNotAllowed)
		return
	}
	if s.antBrowser == nil {
		jsonResponse(w, http.StatusServiceUnavailable, map[string]string{"error": "指纹浏览器服务未就绪"})
		return
	}
	jsonResponse(w, http.StatusOK, s.antBrowser.KernelStatus())
}

func (s *Server) handleAntBrowserKernelDownload(w http.ResponseWriter, r *http.Request) {
	w.Header().Set("Cache-Control", "no-store")
	if r.Method != http.MethodPost {
		http.Error(w, "Method not allowed", http.StatusMethodNotAllowed)
		return
	}
	if s.antBrowser == nil {
		jsonResponse(w, http.StatusServiceUnavailable, map[string]string{"error": "指纹浏览器服务未就绪"})
		return
	}
	var payload struct {
		Proxy       bool   `json:"proxy"`
		DownloadURL string `json:"download_url"`
	}
	if r.Body != nil {
		r.Body = http.MaxBytesReader(w, r.Body, 4096)
		dec := json.NewDecoder(r.Body)
		dec.DisallowUnknownFields()
		if err := dec.Decode(&payload); err != nil && !errors.Is(err, io.EOF) {
			jsonResponse(w, http.StatusBadRequest, map[string]string{"error": "下载参数格式错误"})
			return
		}
	}
	if err := s.antBrowser.DownloadKernel(payload.Proxy, payload.DownloadURL); err != nil {
		jsonResponse(w, http.StatusConflict, map[string]string{"error": err.Error()})
		return
	}
	jsonResponse(w, http.StatusOK, map[string]any{
		"success": true,
		"kernel":  s.antBrowser.KernelStatus(),
	})
}

func (s *Server) handleAntBrowserCheckIP(w http.ResponseWriter, r *http.Request, store *db.Store) {
	w.Header().Set("Cache-Control", "no-store")
	if r.Method != http.MethodPost {
		http.Error(w, "Method not allowed", http.StatusMethodNotAllowed)
		return
	}
	if s.antBrowser == nil {
		jsonResponse(w, http.StatusServiceUnavailable, map[string]string{"error": "指纹浏览器服务未就绪"})
		return
	}
	ctx, cancel := context.WithTimeout(r.Context(), 25*time.Second)
	defer cancel()
	result, err := s.antBrowser.CheckStoreIP(ctx, storeToAntRef(*store))
	if err != nil {
		jsonResponse(w, http.StatusBadGateway, map[string]string{"error": err.Error()})
		return
	}
	jsonResponse(w, http.StatusOK, map[string]any{
		"success": true,
		"result":  result,
	})
}
