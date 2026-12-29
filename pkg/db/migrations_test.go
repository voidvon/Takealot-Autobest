package db

import (
	"database/sql"
	"path/filepath"
	"strings"
	"testing"
)

func TestLegacyNumberMigrationPreservesLinks(t *testing.T) {
	path := filepath.Join(t.TempDir(), "old.db")
	legacy, err := sql.Open("sqlite", path)
	if err != nil {
		t.Fatal(err)
	}
	for number, schema := range map[string]string{"shipment_number": shipmentsSchema, "batch_id": batchJobsSchema, "booking_number": dcBookingsSchema} {
		legacySchema := strings.Replace(schema, "UNIQUE(store_id, "+number+")", "UNIQUE("+number+")", 1)
		if _, err := legacy.Exec(legacySchema); err != nil {
			t.Fatal(err)
		}
	}
	_, err = legacy.Exec(`
		INSERT INTO shipments(id,store_id,shipment_number,notes) VALUES(78,'branch','SH-7','legacy');
		INSERT INTO dc_bookings(id,store_id,booking_number,shipment_id,destination_dc,booking_date) VALUES(17,'branch','BK-7',78,'JHB','2026-12-31');
		INSERT INTO batch_jobs(id,store_id,batch_id,item_count,status,result_summary) VALUES(42,'branch','job7',30,'done','legacy');
	`)
	if err != nil {
		t.Fatal(err)
	}
	if err := legacy.Close(); err != nil {
		t.Fatal(err)
	}
	for i := 0; i < 2; i++ {
		d, err := New(path)
		if err != nil {
			t.Fatal(err)
		}
		if i == 0 {
			if _, err := d.CreateStoreShipment("other", "SH-7", "draft", "JHB", "", nil); err != nil {
				t.Fatal(err)
			}
			if err := d.RecordStoreBatchJob("other", "job7", "new", 9, "queued"); err != nil {
				t.Fatal(err)
			}
			if err := d.UpdateStoreBatchJob("other", "job7", "running", "other"); err != nil {
				t.Fatal(err)
			}
			if _, err := d.conn.Exec(`INSERT INTO dc_bookings(store_id,booking_number,shipment_id,destination_dc,booking_date) VALUES('other','BK-7',78,'CPT','2026-12-31')`); err != nil {
				t.Fatal(err)
			}
		}
		jobs, err := d.GetStoreBatchJobs("branch", 10)
		if err != nil || len(jobs) != 1 || jobs[0].ID != 42 || jobs[0].ItemCount != 30 || jobs[0].Status != "done" || jobs[0].ResultSummary != "legacy" {
			t.Fatalf("legacy job changed: %+v %v", jobs, err)
		}
		jobs, err = d.GetStoreBatchJobs("other", 10)
		if err != nil || len(jobs) != 1 || jobs[0].Status != "running" || jobs[0].ResultSummary != "other" {
			t.Fatalf("new job changed: %+v %v", jobs, err)
		}
		bookings, err := d.GetStoreBookings("branch")
		if err != nil || len(bookings) != 1 || bookings[0].ID != 17 || bookings[0].ShipmentID != 78 || bookings[0].ShipmentNo != "SH-7" {
			t.Fatalf("lost link %+v %v", bookings, err)
		}
		bookings, err = d.GetStoreBookings("other")
		if err != nil || len(bookings) != 1 || bookings[0].ShipmentNo != "" {
			t.Fatalf("foreign link revealed: %+v %v", bookings, err)
		}
		if err := d.Close(); err != nil {
			t.Fatal(err)
		}
	}
}

func TestRestartDoesNotRestoreClearedStoreAuthorization(t *testing.T) {
	path := filepath.Join(t.TempDir(), "legacy.db")
	d, err := New(path)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := d.EnsureDefaultStore("old", 3, 4, 15, 10, 444, 129); err != nil {
		t.Fatal(err)
	}
	if _, err := d.UpdateStore("default", func(s *Store) error { s.Authorization = ""; return nil }); err != nil {
		t.Fatal(err)
	}
	d.Close()
	d, err = New(path)
	if err != nil {
		t.Fatal(err)
	}
	defer d.Close()
	st, err := d.EnsureDefaultStore("old", 1, 1, 5, 1, 1000, 120)
	if err != nil || st.ID != "default" || st.Authorization != "" || st.IntervalMinutes != 15 || st.BulkStock != 10 {
		t.Fatalf("restored stale configuration: %+v %v", st, err)
	}
}
