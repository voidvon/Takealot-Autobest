package server

import (
	"encoding/json"
	"fmt"
	"net/http"
	"strings"

	"takealot/pkg/config"
	"takealot/pkg/db"
)

func (s *Server) handleTargets(w http.ResponseWriter, r *http.Request, store *db.Store) {
	switch r.Method {
	case http.MethodGet:
		targets, err := s.db.LoadStoreTargets(store.ID)
		if err != nil {
			storeError(w, err)
			return
		}
		jsonResponse(w, http.StatusOK, targets)
	case http.MethodPost:
		// Accept the legacy {targets: ...} wrapper as well as a direct map.
		var raw json.RawMessage
		var wrapper struct {
			Targets map[string]config.Target `json:"targets"`
		}
		if json.NewDecoder(r.Body).Decode(&raw) != nil || json.Unmarshal(raw, &wrapper) != nil ||
			(wrapper.Targets == nil && json.Unmarshal(raw, &wrapper.Targets) != nil) || wrapper.Targets == nil {
			jsonResponse(w, http.StatusBadRequest, map[string]string{"error": "监控配置格式错误"})
			return
		}
		s.saveTargets(w, map[string]map[string]config.Target{store.ID: wrapper.Targets}, store.ID, store.Name)
	default:
		http.Error(w, "Method not allowed", http.StatusMethodNotAllowed)
	}
}

func (s *Server) handleBatchTargets(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodPost {
		http.Error(w, "Method not allowed", http.StatusMethodNotAllowed)
		return
	}
	id, err := requestStoreID(r)
	var batch struct {
		Stores map[string]map[string]config.Target `json:"stores"`
	}
	if err != nil || id != "all" || json.NewDecoder(r.Body).Decode(&batch) != nil || len(batch.Stores) == 0 {
		storeError(w, db.ErrStoreID)
		return
	}
	s.saveTargets(w, batch.Stores, "all", "全部店铺")
}

func (s *Server) saveTargets(w http.ResponseWriter, groups map[string]map[string]config.Target, id, name string) {
	if s.db == nil {
		jsonResponse(w, http.StatusServiceUnavailable, map[string]string{"error": "店铺数据库不可用"})
		return
	}
	for _, targets := range groups {
		for key, target := range targets {
			if strings.TrimSpace(key) == "" || target.MinPrice < 0 || target.MaxPrice < 0 || (target.Selected && target.MinPrice <= 0) || (target.MaxPrice > 0 && target.MaxPrice < target.MinPrice) {
				jsonResponse(w, http.StatusBadRequest, map[string]string{"error": fmt.Sprintf("商品 %s 的价格保护范围无效，勾选监控前必须设置大于 0 的底价，封顶价不能低于底价", key)})
				return
			}
		}
	}
	if err := s.db.SaveBatchTargets(groups); err != nil {
		storeError(w, err)
		return
	}
	count := 0
	for _, targets := range groups {
		count += len(targets)
	}
	if s.eng != nil {
		s.eng.Log(fmt.Sprintf("已保存 %d 条监控配置", count), "INFO", id, name)
	}
	jsonResponse(w, http.StatusOK, map[string]any{"success": true, "message": "监控配置保存成功", "count": count})
}
