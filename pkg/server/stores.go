package server

import (
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"strings"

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
	case errors.Is(err, db.ErrStoreConflict):
		jsonResponse(w, http.StatusConflict, map[string]string{"error": err.Error()})
	case errors.Is(err, db.ErrStoreID), errors.Is(err, db.ErrStoreName):
		jsonResponse(w, http.StatusBadRequest, map[string]string{"error": err.Error()})
	case errors.Is(err, sql.ErrNoRows):
		jsonResponse(w, http.StatusNotFound, map[string]string{"error": "店铺不存在"})
	default:
		jsonResponse(w, http.StatusInternalServerError, map[string]string{"error": "店铺数据读写失败"})
	}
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
			ID      string  `json:"id"`
			StoreID *string `json:"store_id"`
		}
		if json.NewDecoder(r.Body).Decode(&payload) != nil || json.Unmarshal(payload, &target) != nil {
			jsonResponse(w, http.StatusBadRequest, map[string]string{"error": "店铺数据格式错误"})
			return
		}
		if !matchesStore(r, target.ID) || (target.StoreID != nil && *target.StoreID != target.ID) {
			storeError(w, db.ErrStoreID)
			return
		}
		store, err := s.db.UpdateStore(target.ID, func(st *db.Store) error {
			return json.Unmarshal(payload, st)
		})
		if err != nil {
			storeError(w, err)
			return
		}
		if s.clientPool != nil {
			s.clientPool.GetOrCreate(store.ID, store.Authorization, store.ProxyURL)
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
		if _, err := s.db.GetStore(id); err != nil {
			storeError(w, err)
			return
		}
		s.eng.StopReprice(id)
		if err := s.db.DeleteStore(id); err != nil {
			jsonResponse(w, http.StatusBadRequest, map[string]any{"error": err.Error()})
			return
		}
		s.clientPool.Remove(id)
		s.eng.Log(fmt.Sprintf("🗑️ 已删除店铺 (ID: %s)", id), "WARN", id)
		jsonResponse(w, http.StatusOK, map[string]any{
			"success": true,
			"message": "店铺已删除",
		})

	default:
		http.Error(w, "Method not allowed", http.StatusMethodNotAllowed)
	}
}
