package api

import (
	"encoding/json"
	"io"
	"net/http"
	"strings"
	"testing"
	"time"
)

type offerTestTransport func(*http.Request) (*http.Response, error)

func (f offerTestTransport) RoundTrip(r *http.Request) (*http.Response, error) { return f(r) }

func TestResolveTSINAndUpdateOffer(t *testing.T) {
	client := NewClient("store-token")
	client.minInterval = time.Nanosecond
	calls := 0
	client.httpClient.Transport = offerTestTransport(func(r *http.Request) (*http.Response, error) {
		calls++
		if r.Header.Get("Authorization") != "Key store-token" {
			t.Fatal("request lost the owning store's credentials")
		}
		switch calls {
		case 1:
			if r.Method != http.MethodGet || r.URL.Path != "/v2/offers/detailed" || r.URL.Query().Get("tsin_id") != "12345" {
				t.Fatalf("unexpected lookup request: %s %s", r.Method, r.URL)
			}
			return &http.Response{StatusCode: http.StatusOK, Body: io.NopCloser(strings.NewReader(`{"offers":[{"tsin_id":99999,"offer_id":11111},{"tsin_id":12345,"offer_id":76543}]}`))}, nil
		case 2:
			if r.Method != http.MethodPatch || r.URL.Path != "/v2/offers/offer/76543" {
				t.Fatalf("PATCH must use the seller Offer ID, got %s %s", r.Method, r.URL)
			}
			var payload map[string]int
			if err := json.NewDecoder(r.Body).Decode(&payload); err != nil {
				t.Fatal(err)
			}
			if payload["selling_price"] != 450 || payload["rrp"] != 600 {
				t.Fatalf("unexpected price payload: %+v", payload)
			}
			return &http.Response{StatusCode: http.StatusNoContent, Body: http.NoBody}, nil
		default:
			t.Fatal("unexpected additional request")
			return nil, nil
		}
	})
	offerID, err := client.GetOfferIDByTSIN("12345")
	if err != nil {
		t.Fatal(err)
	}
	if err := client.UpdateSingleOffer(offerID, map[string]any{"selling_price": 450, "rrp": 600}); err != nil {
		t.Fatal(err)
	}
	if calls != 2 {
		t.Fatalf("expected lookup and PATCH, got %d requests", calls)
	}
}

func TestResolveTSINRejectsMissingOffer(t *testing.T) {
	for _, tc := range []struct {
		name string
		tsin string
		code int
		body string
	}{
		{"empty identifier", "", 200, `{}`},
		{"invalid identifier", "12345&tsin_id=99999", 200, `{}`},
		{"empty list", "12345", 200, `{"offers":[]}`},
		{"different product", "12345", 200, `{"offers":[{"tsin_id":99999,"offer_id":76543}]}`},
		{"missing offer ID", "12345", 200, `{"offers":[{"tsin_id":12345,"offer_id":0}]}`},
		{"upstream error", "12345", 500, `{"message":"lookup failed"}`},
	} {
		t.Run(tc.name, func(t *testing.T) {
			client := NewClient("store-token")
			client.httpClient.Transport = offerTestTransport(func(r *http.Request) (*http.Response, error) {
				if r.Method != http.MethodGet {
					t.Fatal("lookup sent a mutation request")
				}
				return &http.Response{StatusCode: tc.code, Body: io.NopCloser(strings.NewReader(tc.body))}, nil
			})
			if id, err := client.GetOfferIDByTSIN(tc.tsin); err == nil || id != "" {
				t.Fatalf("invalid lookup returned id=%q, error=%v", id, err)
			}
		})
	}
}

func TestOfficialOfferUnmarshalLeadtimeStock(t *testing.T) {
	raw := `{
		"offer_id": 1001,
		"tsin_id": 2002,
		"sku": "SKU-1",
		"selling_price": 299,
		"leadtime_days": 3,
		"catalogue_quality_score": "N/A",
		"leadtime_stock": [
			{"merchant_warehouse": {"warehouse_id": 9058, "name": "JHB Direct"}, "quantity_available": 12},
			{"merchant_warehouse": {"warehouse_id": 9059, "name": "CPT Direct"}, "quantity_available": 8}
		]
	}`
	var item OfficialOfferItem
	if err := json.Unmarshal([]byte(raw), &item); err != nil {
		t.Fatal(err)
	}
	if len(item.LeadtimeStock) != 2 {
		t.Fatalf("expected 2 leadtime stock entries, got %d", len(item.LeadtimeStock))
	}
	if item.LeadtimeStock[0].MerchantWarehouse.WarehouseID != 9058 || item.LeadtimeStock[0].MerchantWarehouse.Name != "JHB Direct" {
		t.Fatalf("unexpected warehouse metadata: %+v", item.LeadtimeStock[0])
	}
	if item.LeadtimeStockTotal != 20 {
		t.Fatalf("expected LeadtimeStockTotal=20, got %d", item.LeadtimeStockTotal)
	}
}

func TestGetAllOfficialOffersPaginationAndDedup(t *testing.T) {
	client := NewClient("store-token")
	client.minInterval = time.Nanosecond
	pagesRequested := 0
	client.httpClient.Transport = offerTestTransport(func(r *http.Request) (*http.Response, error) {
		if r.Method != http.MethodGet || r.URL.Path != "/v2/offers" {
			t.Fatalf("unexpected request: %s %s", r.Method, r.URL)
		}
		pagesRequested++
		page := r.URL.Query().Get("page_number")
		if r.URL.Query().Get("page_size") != "100" {
			t.Fatalf("expected page_size=100, got %s", r.URL.Query().Get("page_size"))
		}
		switch page {
		case "1":
			offers := make([]map[string]any, 0, 100)
			for i := 1; i <= 100; i++ {
				offers = append(offers, map[string]any{
					"offer_id": i,
					"tsin_id":  1000 + i,
					"status":   "Not Buyable",
					"leadtime_stock": []map[string]any{
						{"merchant_warehouse": map[string]any{"warehouse_id": 9058, "name": "Main"}, "quantity_available": 0},
					},
				})
			}
			body, _ := json.Marshal(map[string]any{
				"page_number":   1,
				"page_size":     100,
				"total_results": 102,
				"offers":        offers,
			})
			return &http.Response{StatusCode: http.StatusOK, Body: io.NopCloser(strings.NewReader(string(body)))}, nil
		case "2":
			// Include duplicate offer_id 100 plus 2 new offers
			body := `{"page_number":2,"page_size":100,"total_results":102,"offers":[{"offer_id":100,"tsin_id":1100},{"offer_id":101,"tsin_id":1101},{"offer_id":102,"tsin_id":1102}]}`
			return &http.Response{StatusCode: http.StatusOK, Body: io.NopCloser(strings.NewReader(body))}, nil
		default:
			t.Fatalf("unexpected page %s", page)
			return nil, nil
		}
	})

	res, err := client.GetAllOfficialOffers(10000)
	if err != nil {
		t.Fatal(err)
	}
	if pagesRequested != 2 {
		t.Fatalf("expected 2 pages fetched, got %d", pagesRequested)
	}
	if len(res.Offers) != 102 {
		t.Fatalf("expected 102 deduplicated offers, got %d", len(res.Offers))
	}
	if res.Offers[0].LeadtimeStockTotal != 0 || res.Offers[0].LeadtimeStock[0].MerchantWarehouse.WarehouseID != 9058 {
		t.Fatalf("unexpected leadtime stock on first offer: %+v", res.Offers[0])
	}
}

func TestInvoiceUsesStoreClient(t *testing.T) {
	client := NewClient("invoice-shop")
	client.httpClient.Transport = offerTestTransport(func(r *http.Request) (*http.Response, error) {
		if r.Header.Get("Authorization") != "Key invoice-shop" || r.Method != http.MethodGet || r.URL.Path != "/v1/sales/orders/79/customer_invoices/31" {
			t.Fatal("invoice was requested outside its order context")
		}
		return &http.Response{StatusCode: http.StatusOK, Body: io.NopCloser(strings.NewReader("mock-pdf"))}, nil
	})
	doc, err := client.OpenCustomerInvoice(79, 31)
	if err != nil {
		t.Fatal(err)
	}
	defer doc.Close()
	if data, err := io.ReadAll(doc); err != nil || string(data) != "mock-pdf" {
		t.Fatal(err)
	}
}
