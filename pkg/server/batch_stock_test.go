package server

import (
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"strings"
	"testing"

	"takealot/pkg/api"
	"takealot/pkg/config"
	"takealot/pkg/db"
	"takealot/pkg/engine"
)

func TestOfficialOffersAllAndBatchLeadtimeStock(t *testing.T) {
	dir := t.TempDir()
	database, err := db.New(filepath.Join(dir, "batch_stock.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer database.Close()

	if err := database.SaveStore(db.Store{ID: "s1", Name: "DirectStore", Authorization: "test-key"}); err != nil {
		t.Fatal(err)
	}

	pool := api.NewClientPool()
	var submittedBatch []map[string]any
	pool.SetRequestTransport(func(_, _ string, r *http.Request, _ func(*http.Request) (*http.Response, error)) (*http.Response, error) {
		switch {
		case r.Method == http.MethodGet && r.URL.Path == "/v2/offers":
			body := `{
				"page_number": 1,
				"page_size": 100,
				"total_results": 2,
				"offers": [
					{
						"offer_id": 501,
						"tsin_id": 9001,
						"sku": "DIRECT-1",
						"selling_price": 199,
						"leadtime_days": 3,
						"status": "Not Buyable",
						"leadtime_stock": [
							{"merchant_warehouse": {"warehouse_id": 9058, "name": "JHB Direct"}, "quantity_available": 0}
						]
					},
					{
						"offer_id": 502,
						"tsin_id": 9002,
						"sku": "DIRECT-2",
						"selling_price": 299,
						"leadtime_days": 3,
						"status": "Buyable",
						"leadtime_stock": [
							{"merchant_warehouse": {"warehouse_id": 9058, "name": "JHB Direct"}, "quantity_available": 15}
						]
					}
				]
			}`
			return &http.Response{StatusCode: http.StatusOK, Body: io.NopCloser(strings.NewReader(body))}, nil

		case r.Method == http.MethodPost && r.URL.Path == "/v2/offers/batch":
			if err := json.NewDecoder(r.Body).Decode(&submittedBatch); err != nil {
				t.Fatalf("failed to decode batch body: %v", err)
			}
			respBody := `{"batch_id": "batch-999", "status": {"id": 1, "description": "Pending"}}`
			return &http.Response{StatusCode: http.StatusAccepted, Body: io.NopCloser(strings.NewReader(respBody))}, nil

		case r.Method == http.MethodGet && r.URL.Path == "/v2/offers/batch/batch-999":
			// Takealot Swagger V2OfferBatch returns singular "result"
			respBody := `{
				"batch_id": "batch-999",
				"status": {"id": 3, "description": "Completed"},
				"result": [
					{"offer": {"offer_id": 501, "sku": "DIRECT-1", "status": "Buyable"}, "validation_errors": []},
					{"offer": {"offer_id": 502, "sku": "DIRECT-2", "status": "Not Buyable"}, "validation_errors": [{"code": "INVALID_WAREHOUSE", "message": "Warehouse mismatch"}]}
				]
			}`
			return &http.Response{StatusCode: http.StatusOK, Body: io.NopCloser(strings.NewReader(respBody))}, nil

		default:
			t.Fatalf("unexpected upstream call: %s %s", r.Method, r.URL)
			return nil, nil
		}
	})

	srv := NewServer(config.NewManager(dir), pool, engine.NewEngine(nil, pool, database, nil), database, nil, nil, nil, nil, "test")

	// 1. GET /api/official/offers/all
	reqAll := httptest.NewRequest(http.MethodGet, "http://127.0.0.1:8000/api/official/offers/all", nil)
	reqAll.Header.Set("X-Store-Id", "s1")
	recAll := httptest.NewRecorder()
	srv.Handler().ServeHTTP(recAll, reqAll)
	if recAll.Code != http.StatusOK {
		t.Fatalf("offers/all failed: code=%d body=%s", recAll.Code, recAll.Body.String())
	}
	var allPayload struct {
		TotalResults int                     `json:"total_results"`
		StoreID      string                  `json:"store_id"`
		StoreName    string                  `json:"store_name"`
		Offers       []api.OfficialOfferItem `json:"offers"`
	}
	if err := json.Unmarshal(recAll.Body.Bytes(), &allPayload); err != nil {
		t.Fatal(err)
	}
	if allPayload.TotalResults != 2 || len(allPayload.Offers) != 2 || allPayload.StoreID != "s1" || allPayload.StoreName != "DirectStore" {
		t.Fatalf("unexpected offers/all response: %+v", allPayload)
	}
	if allPayload.Offers[0].LeadtimeStockTotal != 0 || allPayload.Offers[1].LeadtimeStockTotal != 15 {
		t.Fatalf("unexpected leadtime_stock_total values: %d, %d", allPayload.Offers[0].LeadtimeStockTotal, allPayload.Offers[1].LeadtimeStockTotal)
	}

	// 2. POST /api/official/offers/batch with leadtime_stock
	batchReqBody := `{
		"action_type": "batch_leadtime_stock",
		"offers": [
			{
				"offer_id": 501,
				"leadtime_days": 3,
				"leadtime_stock": [{"merchant_warehouse_id": 9058, "quantity": 50}],
				"status_action": "Re-enable"
			}
		]
	}`
	reqBatch := httptest.NewRequest(http.MethodPost, "http://127.0.0.1:8000/api/official/offers/batch", strings.NewReader(batchReqBody))
	reqBatch.Header.Set("X-Store-Id", "s1")
	recBatch := httptest.NewRecorder()
	srv.Handler().ServeHTTP(recBatch, reqBatch)
	if recBatch.Code != http.StatusOK {
		t.Fatalf("offers/batch failed: code=%d body=%s", recBatch.Code, recBatch.Body.String())
	}
	if len(submittedBatch) != 1 || submittedBatch[0]["offer_id"] != float64(501) {
		t.Fatalf("unexpected upstream batch payload: %+v", submittedBatch)
	}

	jobs, err := database.GetStoreBatchJobs("s1", 10)
	if err != nil || len(jobs) != 1 || jobs[0].BatchID != "batch-999" || jobs[0].ActionType != "batch_leadtime_stock" || jobs[0].ItemCount != 1 || jobs[0].Status != "Pending" {
		t.Fatalf("submitted job missing from store: %+v %v", jobs, err)
	}
	if err := database.RecordStoreBatchJob("s2", "batch-999", "batch_update", 3, "Pending"); err != nil {
		t.Fatal(err)
	}

	// 3. GET /api/official/offers/batch/status normalizes "result" -> both "result" and "results"
	reqStatus := httptest.NewRequest(http.MethodGet, "http://127.0.0.1:8000/api/official/offers/batch/status?batch_id=batch-999", nil)
	reqStatus.Header.Set("X-Store-Id", "s1")
	recStatus := httptest.NewRecorder()
	srv.Handler().ServeHTTP(recStatus, reqStatus)
	if recStatus.Code != http.StatusOK {
		t.Fatalf("batch/status failed: code=%d body=%s", recStatus.Code, recStatus.Body.String())
	}
	var statusPayload struct {
		BatchID string `json:"batch_id"`
		Result  []any  `json:"result"`
		Results []any  `json:"results"`
	}
	if err := json.Unmarshal(recStatus.Body.Bytes(), &statusPayload); err != nil {
		t.Fatal(err)
	}
	if len(statusPayload.Result) != 2 || len(statusPayload.Results) != 2 {
		t.Fatalf("expected both result and results normalized with 2 items, got result=%d results=%d", len(statusPayload.Result), len(statusPayload.Results))
	}
	for id, want := range map[string]string{"s1": "Completed", "s2": "Pending"} {
		jobs, err := database.GetStoreBatchJobs(id, 10)
		if err != nil || len(jobs) != 1 || jobs[0].Status != want || strings.Contains(jobs[0].ResultSummary, "INVALID_WAREHOUSE") != (id == "s1") {
			t.Fatalf("batch status mixed stores: %s %+v %v", id, jobs, err)
		}
	}
}
