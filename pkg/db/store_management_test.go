package db

import (
	"database/sql"
	"fmt"
	"path/filepath"
	"sync"
	"testing"

	"takealot/pkg/config"
)

func TestStoreMigrationKeepsExistingData(t *testing.T) {
	path := filepath.Join(t.TempDir(), "legacy.db")
	legacy, err := sql.Open("sqlite", path)
	if err != nil {
		t.Fatal(err)
	}
	// Real pre-management schema, including a custom primary key and parameters.
	_, err = legacy.Exec(`CREATE TABLE stores (
		id TEXT PRIMARY KEY, name TEXT NOT NULL, authorization TEXT NOT NULL,
		is_active INTEGER, price_decrease_step INTEGER, price_increase_step INTEGER,
		rrp_percentage REAL, interval_minutes INTEGER, bulk_stock INTEGER,
		max_fetch_offers INTEGER, min_price_ratio REAL, proxy_url TEXT,
		created_at DATETIME DEFAULT CURRENT_TIMESTAMP, updated_at DATETIME DEFAULT CURRENT_TIMESTAMP
	);
	INSERT INTO stores VALUES ('old-7','旧店','test-key',0,3,8,141.5,11,4,702,1.7,'test-proxy',
	    CURRENT_TIMESTAMP, CURRENT_TIMESTAMP);
	CREATE TABLE reprice_targets (
		store_id TEXT, target_key TEXT, selected INTEGER, min_price INTEGER, max_price INTEGER,
		updated_at DATETIME, PRIMARY KEY (store_id, target_key)
	);
	INSERT INTO reprice_targets VALUES ('old-7','sku',1,27,180,CURRENT_TIMESTAMP);`)
	if err != nil {
		t.Fatal(err)
	}
	legacy.Close()
	for i := 0; i < 2; i++ {
		d, err := New(path)
		if err != nil {
			t.Fatal(err)
		}
		store, err := d.EnsureDefaultStore("unused", 1, 1, 5, 1, 1000, 120)
		if err != nil || store.ID != "old-7" || store.Name != "旧店" || store.Authorization != "test-key" ||
			store.ProxyURL != "test-proxy" || store.IsActive || store.PriceDecreaseStep != 3 ||
			store.PriceIncreaseStep != 8 || store.RRPPercentage != 141.5 || store.IntervalMinutes != 11 ||
			store.BulkStock != 4 || store.MaxFetchOffers != 702 || store.MinPriceRatio != 1.7 {
			t.Fatalf("legacy store changed: %+v %v", store, err)
		}
		targets, err := d.LoadStoreTargets(store.ID)
		if err != nil || !targets["sku"].Selected || targets["sku"].MinPrice != 27 || targets["sku"].MaxPrice != 180 {
			t.Fatalf("legacy target changed: %+v %v", targets, err)
		}
		rows, err := d.StoreSummaries()
		if err != nil || len(rows) != 1 || !rows[0].APIConfigured || rows[0].Group != "" {
			t.Fatalf("legacy summary: %+v %v", rows, err)
		}
		d.Close()
	}
}

func TestStorePlaceholderVisibility(t *testing.T) {
	for _, tc := range []struct {
		name  string
		setup func(*DB) error
		want  int
	}{
		{"empty", func(d *DB) error { return nil }, 0},
		{"targets", func(d *DB) error { return d.SaveTargets(map[string]config.Target{"sku": {MinPrice: 10}}) }, 1},
		{"shipment", func(d *DB) error {
			_, err := d.CreateShipment("order", "draft", "JHB", "", nil)
			return err
		}, 1},
		{"config", func(d *DB) error {
			_, err := d.UpdateStore("default", func(st *Store) error { st.IntervalMinutes = 30; return nil })
			return err
		}, 1},
	} {
		t.Run(tc.name, func(t *testing.T) {
			d, err := New(filepath.Join(t.TempDir(), "stores.db"))
			if err != nil {
				t.Fatal(err)
			}
			defer d.Close()
			if _, err := d.EnsureDefaultStore("", 1, 1, 5, 1, 1000, 120); err != nil {
				t.Fatal(err)
			}
			if err := tc.setup(d); err != nil {
				t.Fatal(err)
			}
			if rows, err := d.StoreSummaries(); err != nil || len(rows) != tc.want {
				t.Fatalf("%+v %v", rows, err)
			}
			if _, err := d.GetStore("default"); err != nil {
				t.Fatal("default was removed")
			}
		})
	}
}

func TestConcurrentStoreCreation(t *testing.T) {
	d, err := New(filepath.Join(t.TempDir(), "stores.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer d.Close()
	var wg sync.WaitGroup
	for i := range 24 {
		wg.Go(func() {
			if _, err := d.CreateStore(Store{Name: fmt.Sprintf("shop%d", i)}); err != nil {
				t.Error(err)
			}
		})
	}
	wg.Wait()
	if stores, err := d.StoreSummaries(); err != nil || len(stores) != 24 {
		t.Fatalf("lost a store: %d %v", len(stores), err)
	}
	st, err := d.EnsureDefaultStore("unrelated", 1, 1, 5, 1, 1000, 120)
	if err != nil || st.Authorization != "" {
		t.Fatal("legacy credentials copied into new store")
	}
}

func TestLegacyStoreBusinessLinks(t *testing.T) {
	path := filepath.Join(t.TempDir(), "orders.db")
	d, err := New(path)
	if err != nil {
		t.Fatal(err)
	}
	// Use the same product keys in two stores to catch accidental remapping.
	for _, id := range []string{"default", "branch"} {
		if err := d.SaveStore(Store{ID: id, Name: id, Authorization: "test-" + id}); err != nil {
			t.Fatal(err)
		}
		if err := d.SaveStoreCachedOffers(id, []CachedOffer{{Key: "123/456", TSINID: "123", SKU: id}}); err != nil {
			t.Fatal(err)
		}
		if _, err := d.CreateStoreShipment(id, "shipment-"+id, "draft", "CPT", "", []ShipmentItemRecord{{OrderID: 79, SKU: id, ShipQty: 1}}); err != nil {
			t.Fatal(err)
		}
	}
	// Recreate the previous schema in this temporary fixture only.
	if _, err := d.conn.Exec("ALTER TABLE stores DROP COLUMN group_name; ALTER TABLE stores DROP COLUMN seller_name"); err != nil {
		t.Fatal(err)
	}
	d.Close()
	d, err = New(path)
	if err != nil {
		t.Fatal(err)
	}
	defer d.Close()
	rows, err := d.StoreSummaries()
	if err != nil || len(rows) != 2 {
		t.Fatalf("unexpected migration: %+v %v", rows, err)
	}
	for _, id := range []string{"default", "branch"} {
		offers, err := d.LoadStoreCachedOffers(id)
		if err != nil || len(offers) != 1 || offers[0].SKU != id {
			t.Fatalf("lost product ownership: %+v %v", offers, err)
		}
		shipments, err := d.GetStoreShipments(id, "")
		if err != nil || len(shipments) != 1 || shipments[0].StoreID != id || len(shipments[0].Items) != 1 ||
			shipments[0].Items[0].OrderID != 79 || shipments[0].Items[0].SKU != id {
			t.Fatalf("lost order ownership: %+v %v", shipments, err)
		}
	}
}

func TestStoreDeleteRollsBackOnFailedCleanup(t *testing.T) {
	d, err := New(filepath.Join(t.TempDir(), "delete.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer d.Close()
	for _, id := range []string{"a", "b"} {
		if err := d.SaveStore(Store{ID: id, Name: id}); err != nil {
			t.Fatal(err)
		}
		if err := d.SaveStoreTargets(id, map[string]config.Target{"123/456": {MinPrice: 100}}); err != nil {
			t.Fatal(err)
		}
		if err := d.RecordStoreBatchJob(id, "job", "stock", 1, "pending"); err != nil {
			t.Fatal(err)
		}
	}
	if _, err := d.conn.Exec(`CREATE TRIGGER fail_job_cleanup BEFORE DELETE ON batch_jobs BEGIN SELECT RAISE(ABORT, 'fixture'); END;`); err != nil {
		t.Fatal(err)
	}
	if err := d.DeleteStore("a"); err == nil {
		t.Fatal("failed batch cleanup should cancel store deletion")
	}
	if _, err := d.GetStore("a"); err != nil {
		t.Fatal(err)
	}
	if count, err := d.CountStoreTargets("a"); err != nil || count != 1 {
		t.Fatalf("targets not rolled back: %d %v", count, err)
	}
	if _, err := d.conn.Exec("DROP TRIGGER fail_job_cleanup"); err != nil {
		t.Fatal(err)
	}
	if err := d.DeleteStore("a"); err != nil {
		t.Fatal(err)
	}
	for id, want := range map[string]int{"a": 0, "b": 1} {
		jobs, err := d.GetStoreBatchJobs(id, 10)
		if err != nil || len(jobs) != want {
			t.Fatalf("unexpected remaining jobs in %s: %+v %v", id, jobs, err)
		}
	}
}

func TestStoreAntBrowserBindingUniqueness(t *testing.T) {
	d, err := New(filepath.Join(t.TempDir(), "ant-binding.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer d.Close()
	if _, err := d.CreateStore(Store{ID: "a", Name: "Store A"}); err != nil {
		t.Fatal(err)
	}
	if _, err := d.CreateStore(Store{ID: "b", Name: "Store B"}); err != nil {
		t.Fatal(err)
	}
	if err := d.SetStoreAntBrowserBinding("a", "prof-1", "TA_AAA"); err != nil {
		t.Fatal(err)
	}
	// Another store cannot bind the same Ant Browser profile.
	if err := d.SetStoreAntBrowserBinding("b", "prof-1", "TA_AAA"); err != ErrAntProfileBound {
		t.Fatalf("expected ErrAntProfileBound, got %v", err)
	}
	// Partial store update must keep Ant Browser binding intact.
	updated, err := d.UpdateStore("a", func(st *Store) error {
		st.Group = "Home"
		st.AntProfileID = "hijacked"
		return nil
	})
	if err != nil || updated.AntProfileID != "prof-1" || updated.AntLaunchCode != "TA_AAA" {
		t.Fatalf("partial edit corrupted ant binding: %+v %v", updated, err)
	}
	// Unbinding store A allows store B to claim prof-1.
	if err := d.SetStoreAntBrowserBinding("a", "", ""); err != nil {
		t.Fatal(err)
	}
	if err := d.SetStoreAntBrowserBinding("b", "prof-1", "TA_AAA"); err != nil {
		t.Fatalf("expected store B to bind after A unbound: %v", err)
	}
}
