package db

import (
	"fmt"
	"strings"
)

func (d *DB) migrateTable(query string) error {
	tx, err := d.conn.Begin()
	if err != nil {
		return err
	}
	defer tx.Rollback()
	if _, err := tx.Exec(query); err != nil {
		return err
	}
	return tx.Commit()
}

const (
	batchJobsSchema = `CREATE TABLE IF NOT EXISTS batch_jobs (
			id INTEGER PRIMARY KEY AUTOINCREMENT,
			store_id TEXT NOT NULL DEFAULT 'default',
			batch_id TEXT NOT NULL,
			action_type TEXT,
			item_count INTEGER DEFAULT 0,
			status TEXT,
			result_summary TEXT,
			created_at DATETIME DEFAULT CURRENT_TIMESTAMP,
			updated_at DATETIME DEFAULT CURRENT_TIMESTAMP,
			UNIQUE(store_id, batch_id)
		);`
	shipmentsSchema = `CREATE TABLE IF NOT EXISTS shipments (
			id INTEGER PRIMARY KEY AUTOINCREMENT,
			store_id TEXT NOT NULL DEFAULT 'default',
			shipment_number TEXT NOT NULL,
			status TEXT NOT NULL DEFAULT 'draft',
			destination_dc TEXT NOT NULL DEFAULT 'JHB',
			total_items INTEGER DEFAULT 0,
			total_units INTEGER DEFAULT 0,
			total_value REAL DEFAULT 0,
			notes TEXT DEFAULT '',
			created_at DATETIME DEFAULT CURRENT_TIMESTAMP,
			updated_at DATETIME DEFAULT CURRENT_TIMESTAMP,
			UNIQUE(store_id, shipment_number)
		);`
	dcBookingsSchema = `CREATE TABLE IF NOT EXISTS dc_bookings (
			id INTEGER PRIMARY KEY AUTOINCREMENT,
			store_id TEXT NOT NULL DEFAULT 'default',
			booking_number TEXT NOT NULL,
			shipment_id INTEGER DEFAULT 0,
			destination_dc TEXT NOT NULL,
			booking_date TEXT NOT NULL,
			time_slot TEXT DEFAULT '',
			carrier_name TEXT DEFAULT '',
			vehicle_reg TEXT DEFAULT '',
			status TEXT NOT NULL DEFAULT 'scheduled',
			notes TEXT DEFAULT '',
			created_at DATETIME DEFAULT CURRENT_TIMESTAMP,
			UNIQUE(store_id, booking_number)
		);`
)

// Older databases required external numbers to be globally unique. Preserve
// local primary keys (including links from shipment_items and dc_bookings)
// while allowing the same external number in two stores.
func (d *DB) migrateStoreNumbers() error {
	for _, table := range []struct{ name, number, schema, columns string }{
		{"batch_jobs", "batch_id", batchJobsSchema, "id, store_id, batch_id, action_type, item_count, status, result_summary, created_at, updated_at"},
		{"shipments", "shipment_number", shipmentsSchema, "id, store_id, shipment_number, status, destination_dc, total_items, total_units, total_value, notes, created_at, updated_at"},
		{"dc_bookings", "booking_number", dcBookingsSchema, "id, store_id, booking_number, shipment_id, destination_dc, booking_date, time_slot, carrier_name, vehicle_reg, status, notes, created_at"},
	} {
		var legacy bool
		err := d.conn.QueryRow(`SELECT EXISTS (
			SELECT 1 FROM pragma_index_list(?) AS idx
			WHERE idx."unique" = 1 AND (SELECT group_concat(name) FROM pragma_index_info(idx.name)) = ?
		)`, table.name, table.number).Scan(&legacy)
		if err != nil {
			return err
		}
		if !legacy {
			continue
		}
		create := strings.Replace(table.schema, "IF NOT EXISTS "+table.name, table.name+"_new", 1)
		query := fmt.Sprintf(`%s
			INSERT INTO %[2]s_new (%[3]s) SELECT %[3]s FROM %[2]s;
			UPDATE sqlite_sequence SET seq = MAX(seq, COALESCE((SELECT seq FROM sqlite_sequence WHERE name = '%[2]s'), 0))
			WHERE name = '%[2]s_new';
			DROP TABLE %[2]s;
			ALTER TABLE %[2]s_new RENAME TO %[2]s;`, create, table.name, table.columns)
		if err := d.migrateTable(query); err != nil {
			return fmt.Errorf("迁移 %s 失败: %w", table.name, err)
		}
	}
	return nil
}
