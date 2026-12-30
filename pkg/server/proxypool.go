package server

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"strings"
	"time"

	"takealot/pkg/proxypool"
)

func (s *Server) SetProxyPool(mgr *proxypool.Manager) { s.proxyPool = mgr }

func (s *Server) handleProxyPoolStatus(w http.ResponseWriter, r *http.Request) {
	w.Header().Set("Cache-Control", "no-store")
	if r.Method != http.MethodGet {
		http.Error(w, "Method not allowed", http.StatusMethodNotAllowed)
		return
	}
	if s.proxyPool == nil {
		jsonResponse(w, http.StatusServiceUnavailable, map[string]string{"error": "代理池服务未就绪"})
		return
	}
	jsonResponse(w, http.StatusOK, s.proxyPool.Status())
}

func (s *Server) handleProxyPoolConfig(w http.ResponseWriter, r *http.Request) {
	w.Header().Set("Cache-Control", "no-store")
	if r.Method != http.MethodPut {
		http.Error(w, "Method not allowed", http.StatusMethodNotAllowed)
		return
	}
	if s.proxyPool == nil {
		jsonResponse(w, http.StatusServiceUnavailable, map[string]string{"error": "代理池服务未就绪"})
		return
	}
	r.Body = http.MaxBytesReader(w, r.Body, 8192)
	var patch proxypool.ConfigPatch
	dec := json.NewDecoder(r.Body)
	dec.DisallowUnknownFields()
	if err := dec.Decode(&patch); err != nil {
		jsonResponse(w, http.StatusBadRequest, map[string]string{"error": "代理池配置格式错误"})
		return
	}
	snap, err := s.proxyPool.UpdateConfig(patch)
	if err != nil {
		jsonResponse(w, http.StatusBadRequest, map[string]string{"error": err.Error()})
		return
	}
	jsonResponse(w, http.StatusOK, map[string]any{
		"success": true,
		"status":  snap,
	})
}

func (s *Server) handleProxyPoolKernel(w http.ResponseWriter, r *http.Request) {
	w.Header().Set("Cache-Control", "no-store")
	if r.Method != http.MethodGet {
		http.Error(w, "Method not allowed", http.StatusMethodNotAllowed)
		return
	}
	if s.proxyPool == nil {
		jsonResponse(w, http.StatusServiceUnavailable, map[string]string{"error": "代理池服务未就绪"})
		return
	}
	jsonResponse(w, http.StatusOK, s.proxyPool.KernelStatus())
}

func (s *Server) handleProxyPoolKernelDownload(w http.ResponseWriter, r *http.Request) {
	w.Header().Set("Cache-Control", "no-store")
	if r.Method != http.MethodPost {
		http.Error(w, "Method not allowed", http.StatusMethodNotAllowed)
		return
	}
	if s.proxyPool == nil {
		jsonResponse(w, http.StatusServiceUnavailable, map[string]string{"error": "代理池服务未就绪"})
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
	if err := s.proxyPool.DownloadKernel(payload.Proxy, payload.DownloadURL); err != nil {
		jsonResponse(w, http.StatusConflict, map[string]string{"error": err.Error()})
		return
	}
	jsonResponse(w, http.StatusOK, map[string]any{
		"success": true,
		"kernel":  s.proxyPool.KernelStatus(),
	})
}

func (s *Server) handleProxyPoolSubscriptionImport(w http.ResponseWriter, r *http.Request) {
	w.Header().Set("Cache-Control", "no-store")
	if r.Method != http.MethodPost {
		http.Error(w, "Method not allowed", http.StatusMethodNotAllowed)
		return
	}
	if s.proxyPool == nil {
		jsonResponse(w, http.StatusServiceUnavailable, map[string]string{"error": "代理池服务未就绪"})
		return
	}
	r.Body = http.MaxBytesReader(w, r.Body, 8*1024*1024)
	var payload struct {
		Name    string `json:"name"`
		URL     string `json:"url"`
		Content string `json:"content"`
	}
	dec := json.NewDecoder(r.Body)
	dec.DisallowUnknownFields()
	if err := dec.Decode(&payload); err != nil {
		jsonResponse(w, http.StatusBadRequest, map[string]string{"error": "导入请求格式错误"})
		return
	}
	ctx, cancel := context.WithTimeout(r.Context(), 30*time.Second)
	defer cancel()
	res, err := s.proxyPool.ImportSubscription(ctx, payload.Name, payload.URL, payload.Content)
	if err != nil {
		jsonResponse(w, http.StatusBadRequest, map[string]string{"error": err.Error()})
		return
	}
	jsonResponse(w, http.StatusOK, map[string]any{
		"success": true,
		"result":  res,
		"status":  s.proxyPool.Status(),
	})
}

func (s *Server) handleProxyPoolSubscriptionRefresh(w http.ResponseWriter, r *http.Request) {
	w.Header().Set("Cache-Control", "no-store")
	if r.Method != http.MethodPost {
		http.Error(w, "Method not allowed", http.StatusMethodNotAllowed)
		return
	}
	if s.proxyPool == nil {
		jsonResponse(w, http.StatusServiceUnavailable, map[string]string{"error": "代理池服务未就绪"})
		return
	}
	r.Body = http.MaxBytesReader(w, r.Body, 4096)
	var payload struct {
		ID string `json:"id"`
	}
	dec := json.NewDecoder(r.Body)
	dec.DisallowUnknownFields()
	if err := dec.Decode(&payload); err != nil {
		jsonResponse(w, http.StatusBadRequest, map[string]string{"error": "刷新参数格式错误"})
		return
	}
	ctx, cancel := context.WithTimeout(r.Context(), 30*time.Second)
	defer cancel()
	res, err := s.proxyPool.RefreshSubscription(ctx, payload.ID)
	if err != nil {
		jsonResponse(w, http.StatusBadGateway, map[string]string{"error": err.Error()})
		return
	}
	jsonResponse(w, http.StatusOK, map[string]any{
		"success": true,
		"result":  res,
		"status":  s.proxyPool.Status(),
	})
}

func (s *Server) handleProxyPoolSubscriptions(w http.ResponseWriter, r *http.Request) {
	w.Header().Set("Cache-Control", "no-store")
	if s.proxyPool == nil {
		jsonResponse(w, http.StatusServiceUnavailable, map[string]string{"error": "代理池服务未就绪"})
		return
	}
	if r.Method != http.MethodDelete {
		http.Error(w, "Method not allowed", http.StatusMethodNotAllowed)
		return
	}
	id := strings.TrimSpace(r.URL.Query().Get("id"))
	if id == "" {
		jsonResponse(w, http.StatusBadRequest, map[string]string{"error": "缺少订阅 ID"})
		return
	}
	if err := s.proxyPool.DeleteSubscription(id); err != nil {
		jsonResponse(w, http.StatusNotFound, map[string]string{"error": err.Error()})
		return
	}
	jsonResponse(w, http.StatusOK, map[string]any{
		"success": true,
		"status":  s.proxyPool.Status(),
	})
}

func (s *Server) handleProxyPoolNodes(w http.ResponseWriter, r *http.Request) {
	w.Header().Set("Cache-Control", "no-store")
	if s.proxyPool == nil {
		jsonResponse(w, http.StatusServiceUnavailable, map[string]string{"error": "代理池服务未就绪"})
		return
	}
	if r.Method != http.MethodDelete {
		http.Error(w, "Method not allowed", http.StatusMethodNotAllowed)
		return
	}
	id := strings.TrimSpace(r.URL.Query().Get("id"))
	if id == "" {
		jsonResponse(w, http.StatusBadRequest, map[string]string{"error": "缺少节点 ID"})
		return
	}
	if err := s.proxyPool.DeleteNode(id); err != nil {
		jsonResponse(w, http.StatusNotFound, map[string]string{"error": err.Error()})
		return
	}
	jsonResponse(w, http.StatusOK, map[string]any{
		"success": true,
		"status":  s.proxyPool.Status(),
	})
}

func (s *Server) handleProxyPoolNodesTest(w http.ResponseWriter, r *http.Request) {
	w.Header().Set("Cache-Control", "no-store")
	if r.Method != http.MethodPost {
		http.Error(w, "Method not allowed", http.StatusMethodNotAllowed)
		return
	}
	if s.proxyPool == nil {
		jsonResponse(w, http.StatusServiceUnavailable, map[string]string{"error": "代理池服务未就绪"})
		return
	}
	var payload struct {
		NodeID         string `json:"node_id"`
		SubscriptionID string `json:"subscription_id"`
	}
	if r.Body != nil {
		r.Body = http.MaxBytesReader(w, r.Body, 4096)
		dec := json.NewDecoder(r.Body)
		dec.DisallowUnknownFields()
		if err := dec.Decode(&payload); err != nil && !errors.Is(err, io.EOF) {
			jsonResponse(w, http.StatusBadRequest, map[string]string{"error": "测速参数格式错误"})
			return
		}
	}
	ctx, cancel := context.WithTimeout(r.Context(), 90*time.Second)
	defer cancel()
	results, err := s.proxyPool.TestNodes(ctx, strings.TrimSpace(payload.NodeID), strings.TrimSpace(payload.SubscriptionID))
	if err != nil {
		jsonResponse(w, http.StatusBadRequest, map[string]string{"error": err.Error()})
		return
	}
	jsonResponse(w, http.StatusOK, map[string]any{
		"success": true,
		"results": results,
		"status":  s.proxyPool.Status(),
	})
}
