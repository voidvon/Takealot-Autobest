package server

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"strings"
	"time"

	"takealot/pkg/db"
	"takealot/pkg/engine"
)

type managedStore struct {
	db.StoreSummary
	Status engine.RepriceState `json:"status"`
}

func (s *Server) managedStore(item db.StoreSummary) managedStore {
	row := managedStore{StoreSummary: item}
	if s.eng != nil {
		row.Status = s.eng.RepriceState(item.ID)
	}
	return row
}

func storeError(w http.ResponseWriter, err error) {
	var invalidType *json.UnmarshalTypeError
	switch {
	case errors.As(err, &invalidType):
		jsonResponse(w, http.StatusBadRequest, map[string]string{"error": "店铺数据格式错误"})
	case errors.Is(err, db.ErrStoreConflict), errors.Is(err, errStoreBusy), errors.Is(err, db.ErrTargetConflict), errors.Is(err, errProxyChanged):
		jsonResponse(w, http.StatusConflict, map[string]string{"error": err.Error()})
	case errors.Is(err, db.ErrStoreID), errors.Is(err, db.ErrStoreName), errors.Is(err, errInvalidProxyNode):
		jsonResponse(w, http.StatusBadRequest, map[string]string{"error": err.Error()})
	case errors.Is(err, sql.ErrNoRows):
		jsonResponse(w, http.StatusNotFound, map[string]string{"error": "店铺不存在"})
	default:
		jsonResponse(w, http.StatusInternalServerError, map[string]string{"error": "店铺数据读写失败"})
	}
}

var (
	errStoreBusy        = errors.New("请先停止该店铺的跟价任务并等待跟卖结束，再更换授权或代理")
	errInvalidProxyNode = errors.New("所选代理节点不存在或已被删除")
	errProxyChanged     = errors.New("店铺代理配置已变化，请刷新店铺后重新选择代理")
)

func (s *Server) updateStore(id string, edit func(*db.Store) error) (db.Store, error) {
	s.storeLifecycle.Lock()
	defer s.storeLifecycle.Unlock()
	var busy bool
	if s.eng != nil {
		status := s.eng.GetStatus(id)
		busy = status.IsRunning || status.FollowRunning
	}
	var proxyChanged bool
	store, err := s.db.UpdateStore(id, func(st *db.Store) error {
		auth, proxy, proxyNodeID := st.Authorization, st.ProxyURL, st.ProxyNodeID
		if err := edit(st); err != nil {
			return err
		}
		st.ProxyNodeID = strings.TrimSpace(st.ProxyNodeID)
		if st.ProxyNodeID != "" && st.ProxyNodeID != proxyNodeID && s.proxyPool != nil && !s.proxyPool.NodeExists(st.ProxyNodeID) {
			return errInvalidProxyNode
		}
		if busy && (st.Authorization != auth || st.ProxyURL != proxy || st.ProxyNodeID != proxyNodeID) {
			return errStoreBusy
		}
		proxyChanged = st.ProxyURL != proxy || st.ProxyNodeID != proxyNodeID
		return nil
	})
	if err == nil && s.clientPool != nil {
		s.clientPool.GetOrCreate(store.ID, store.Authorization, store.ProxyURL)
	}
	if err == nil && proxyChanged {
		if s.antTransport != nil {
			s.antTransport.ResetStore(store.ID)
		}
		if s.antBrowser != nil {
			ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
			_ = s.antBrowser.StopStore(ctx, storeToAntRef(store))
			cancel()
		}
	}
	return store, err
}

// Only the selected store's settings may request its full configuration.
func (s *Server) handleStoreDetail(w http.ResponseWriter, r *http.Request, store *db.Store) {
	w.Header().Set("Cache-Control", "no-store")
	if r.Method != http.MethodGet {
		http.Error(w, "Method not allowed", http.StatusMethodNotAllowed)
		return
	}
	jsonResponse(w, http.StatusOK, map[string]any{"success": true, "store": store})
}

func (s *Server) handleStores(w http.ResponseWriter, r *http.Request) {
	w.Header().Set("Cache-Control", "no-store")
	if s.db == nil {
		jsonResponse(w, http.StatusServiceUnavailable, map[string]string{"error": "店铺数据库不可用"})
		return
	}
	switch r.Method {
	case http.MethodGet:
		stores, err := s.db.StoreSummaries()
		if err != nil {
			storeError(w, err)
			return
		}
		rows := make([]managedStore, 0, len(stores))
		for _, st := range stores {
			rows = append(rows, s.managedStore(st))
		}
		jsonResponse(w, http.StatusOK, map[string]any{"success": true, "stores": rows})

	case http.MethodPost:
		req := db.Store{IsActive: true}
		if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
			jsonResponse(w, http.StatusBadRequest, map[string]string{"error": "店铺数据格式错误"})
			return
		}
		// Saving is local. API verification is a separate, explicit operation.
		created, err := s.db.CreateStore(req)
		if err != nil {
			storeError(w, err)
			return
		}
		if s.eng != nil {
			s.eng.Log(fmt.Sprintf("🏪 成功添加新店铺: [%s] (ID: %s)", created.Name, created.ID), "SUCCESS", created.ID, created.Name)
		}
		jsonResponse(w, http.StatusOK, map[string]any{"success": true, "store": s.managedStore(created)})

	case http.MethodPut:
		var payload json.RawMessage
		var target struct {
			ID            string  `json:"id"`
			StoreID       *string `json:"store_id"`
			Name          *string `json:"name"`
			ProxyURL      *string `json:"proxy_url"`
			ExpectedProxy *struct {
				NodeID    string  `json:"proxy_node_id"`
				ManualURL *string `json:"proxy_url"`
				HasManual bool    `json:"has_manual_proxy"`
			} `json:"expected_proxy"`
		}
		if json.NewDecoder(r.Body).Decode(&payload) != nil || json.Unmarshal(payload, &target) != nil {
			jsonResponse(w, http.StatusBadRequest, map[string]string{"error": "店铺数据格式错误"})
			return
		}
		if !matchesStore(r, target.ID) || (target.StoreID != nil && *target.StoreID != target.ID) {
			storeError(w, db.ErrStoreID)
			return
		}
		store, err := s.updateStore(target.ID, func(st *db.Store) error {
			if old := target.ExpectedProxy; old != nil {
				if old.NodeID != st.ProxyNodeID || old.HasManual != (strings.TrimSpace(st.ProxyURL) != "") ||
					(old.ManualURL != nil && *old.ManualURL != st.ProxyURL) {
					return errProxyChanged
				}
			} else if target.Name != nil && target.ProxyURL != nil && *target.ProxyURL != st.ProxyURL {
				// Legacy full-form saves include the old URL even on a rename.
				return errProxyChanged
			}
			return json.Unmarshal(payload, st)
		})
		if err != nil {
			storeError(w, err)
			return
		}
		if s.eng != nil {
			s.eng.Log(fmt.Sprintf("🏪 店铺 [%s] 配置已更新", store.Name), "INFO", store.ID, store.Name)
		}
		jsonResponse(w, http.StatusOK, map[string]any{"success": true, "store": s.managedStore(store.Summary())})

	case http.MethodDelete:
		id := r.URL.Query().Get("id")
		var body struct {
			ID      string  `json:"id"`
			StoreID *string `json:"store_id"`
		}
		if err := json.NewDecoder(r.Body).Decode(&body); err != nil && !errors.Is(err, io.EOF) {
			storeError(w, db.ErrStoreID)
			return
		}
		if id == "" {
			id = body.ID
		}
		if (body.ID != "" && body.ID != id) || (body.StoreID != nil && *body.StoreID != id) {
			storeError(w, db.ErrStoreID)
			return
		}
		if strings.TrimSpace(id) == "" || id == "all" || !matchesStore(r, id) || len(r.URL.Query()["id"]) > 1 {
			storeError(w, db.ErrStoreID)
			return
		}
		s.storeLifecycle.Lock()
		defer s.storeLifecycle.Unlock()
		deletedStore, err := s.db.GetStore(id)
		if err != nil {
			storeError(w, err)
			return
		}
		if s.eng != nil {
			if s.eng.GetStatus(id).FollowRunning {
				jsonResponse(w, http.StatusConflict, map[string]string{"error": "跟卖任务正在运行，请等待任务结束后再删除店铺"})
				return
			}
			s.eng.StopReprice(id)
		}
		if err := s.db.DeleteStore(id); err != nil {
			jsonResponse(w, http.StatusBadRequest, map[string]any{"error": err.Error()})
			return
		}
		if s.antTransport != nil {
			s.antTransport.ResetStore(id)
		}
		if s.antBrowser != nil && deletedStore != nil && deletedStore.AntProfileID != "" {
			go func(st db.Store) {
				ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
				defer cancel()
				_ = s.antBrowser.StopStore(ctx, storeToAntRef(st))
			}(*deletedStore)
		}
		if s.clientPool != nil {
			s.clientPool.Remove(id)
		}
		if s.eng != nil {
			s.eng.Log(fmt.Sprintf("🗑️ 已删除店铺 (ID: %s)", id), "WARN", id)
		}
		jsonResponse(w, http.StatusOK, map[string]any{
			"success": true,
			"message": "店铺已删除",
		})

	default:
		http.Error(w, "Method not allowed", http.StatusMethodNotAllowed)
	}
}
