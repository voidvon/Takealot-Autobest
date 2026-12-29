package server

import (
	"bytes"
	"encoding/json"
	"io"
	"net/http"
	"net/url"
	"strings"

	"takealot/pkg/api"
	"takealot/pkg/db"
)

// A header and a query parameter may agree, but neither may override the
// other. EventSource and older clients use the query form.
func requestStoreID(r *http.Request) (string, error) {
	query, err := url.ParseQuery(r.URL.RawQuery)
	headers, ids := r.Header.Values("X-Store-Id"), query["store_id"]
	if err != nil || len(headers) > 1 || len(ids) > 1 {
		return "", db.ErrStoreID
	}
	id := ""
	for _, value := range append(headers, ids...) {
		if value == "" || strings.TrimSpace(value) != value || (id != "" && id != value) {
			return "", db.ErrStoreID
		}
		id = value
	}
	return id, nil
}

func matchesStore(r *http.Request, id string) bool {
	selected, err := requestStoreID(r)
	return err == nil && id != "" && (selected == "" || selected == id)
}

type storeHandler func(http.ResponseWriter, *http.Request, *db.Store)

// Only explicitly registered overview reads may receive the "all" scope.
// Writes to multiple stores use dedicated batch routes.
func (s *Server) singleStore(h storeHandler) http.HandlerFunc {
	return s.scoped(h, false)
}

func (s *Server) withOverview(h storeHandler) http.HandlerFunc {
	return s.scoped(h, true)
}

func (s *Server) scoped(h storeHandler, overview bool) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Cache-Control", "no-store")
		id, err := requestStoreID(r)
		if err != nil || id == "" || (id == "all" && (!overview || r.Method != http.MethodGet)) {
			storeError(w, db.ErrStoreID)
			return
		}
		if s.db == nil {
			jsonResponse(w, http.StatusServiceUnavailable, map[string]string{"error": "店铺数据库不可用"})
			return
		}
		if id == "all" {
			h(w, r, &db.Store{ID: id})
			return
		}
		store, err := s.db.GetStore(id)
		if err != nil {
			storeError(w, err)
			return
		}
		// JSON store_id is a consistency check, never a routing override.
		if r.Method != http.MethodGet && r.Body != nil && r.Body != http.NoBody {
			body, err := io.ReadAll(r.Body)
			var owner struct {
				ID *string `json:"store_id"`
			}
			if err != nil || (len(body) > 0 && json.Unmarshal(body, &owner) != nil) || (owner.ID != nil && *owner.ID != id) {
				storeError(w, db.ErrStoreID)
				return
			}
			r.Body = io.NopCloser(bytes.NewReader(body))
		}
		h(w, r, store)
	}
}

func (s *Server) storeClient(w http.ResponseWriter, r *http.Request, st *db.Store) *api.Client {
	if st.ID == "all" || strings.TrimSpace(st.Authorization) == "" || s.clientPool == nil {
		jsonResponse(w, http.StatusBadRequest, map[string]string{"error": "请先配置店铺 API 授权"})
		return nil
	}
	return s.clientPool.GetOrCreate(st.ID, st.Authorization, st.ProxyURL).WithContext(r.Context())
}
