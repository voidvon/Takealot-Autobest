package db

import (
	"crypto/rand"
	"database/sql"
	"errors"
	"strings"
	"unicode/utf8"
)

// StoreSummary is deliberately independent of Store. Credentials and proxy
// URLs must never be serialized as part of a management response.
type StoreSummary struct {
	ID             string `json:"id"`
	Name           string `json:"name"`
	Group          string `json:"group"`
	APIConfigured  bool   `json:"api_configured"`
	ProxyNodeID    string `json:"proxy_node_id,omitempty"`
	HasManualProxy bool   `json:"has_manual_proxy,omitempty"`
	AntProfileID   string `json:"ant_profile_id,omitempty"`
	AntLaunchCode  string `json:"ant_launch_code,omitempty"`
}

func (s Store) Summary() StoreSummary {
	return StoreSummary{
		ID:             s.ID,
		Name:           s.Name,
		Group:          s.Group,
		APIConfigured:  strings.TrimSpace(s.Authorization) != "",
		ProxyNodeID:    strings.TrimSpace(s.ProxyNodeID),
		HasManualProxy: strings.TrimSpace(s.ProxyURL) != "",
		AntProfileID:   s.AntProfileID,
		AntLaunchCode:  s.AntLaunchCode,
	}
}

func (d *DB) StoreSummaries() ([]StoreSummary, error) {
	d.mu.RLock()
	defer d.mu.RUnlock()

	// Older installations always have a default row. Hide only the original
	// empty placeholder, and leave it in SQLite for legacy imports.
	rows, err := d.conn.Query(`
		SELECT id, name, group_name, length(trim(authorization, char(9,10,13,32))) > 0,
			COALESCE(proxy_node_id, ''), length(trim(COALESCE(proxy_url, ''), char(9,10,13,32))) > 0,
			COALESCE(ant_profile_id, ''), COALESCE(ant_launch_code, '')
		FROM stores WHERE (
			id = 'default' AND name = '默认店铺' AND group_name = '' AND seller_name = ''
			AND authorization = '' AND COALESCE(proxy_url, '') = '' AND COALESCE(proxy_node_id, '') = ''
			AND COALESCE(ant_profile_id, '') = '' AND is_active = 1
			AND price_decrease_step = 1 AND price_increase_step = 1 AND rrp_percentage = 120
			AND interval_minutes = 5 AND bulk_stock = 1 AND max_fetch_offers = 1000
			AND min_price_ratio = 2 AND created_at = updated_at
			AND NOT EXISTS (SELECT 1 FROM reprice_targets WHERE store_id = 'default')
			AND NOT EXISTS (SELECT 1 FROM reprice_owners WHERE store_id = 'default')
			AND NOT EXISTS (SELECT 1 FROM cached_offers WHERE store_id = 'default')
			AND NOT EXISTS (SELECT 1 FROM reprice_history WHERE store_id = 'default')
			AND NOT EXISTS (SELECT 1 FROM follow_history WHERE store_id = 'default')
			AND NOT EXISTS (SELECT 1 FROM batch_jobs WHERE store_id = 'default')
			AND NOT EXISTS (SELECT 1 FROM shipments WHERE store_id = 'default')
			AND NOT EXISTS (SELECT 1 FROM dc_bookings WHERE store_id = 'default')
		) IS NOT TRUE ORDER BY rowid DESC`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	list := make([]StoreSummary, 0)
	for rows.Next() {
		var item StoreSummary
		if err := rows.Scan(&item.ID, &item.Name, &item.Group, &item.APIConfigured, &item.ProxyNodeID, &item.HasManualProxy, &item.AntProfileID, &item.AntLaunchCode); err != nil {
			return nil, err
		}
		list = append(list, item)
	}
	return list, rows.Err()
}

var (
	ErrStoreConflict   = errors.New("店铺别名或 ID 已存在")
	ErrStoreName       = errors.New("请填写 1 至 42 个字符的店铺别名，分组最多 30 个字符")
	ErrStoreID         = errors.New("店铺 ID 无效")
	ErrAntProfileBound = errors.New("该 Ant Browser 实例已绑定到其他店铺，禁止跨店共享")
)

// Keep older stores editable even if their existing names exceed the new
// limits or match another store. Check new names while holding the write lock.
func (d *DB) checkStore(s *Store, old *Store) error {
	if old == nil || s.Group != old.Group {
		s.Group = strings.TrimSpace(s.Group)
		if utf8.RuneCountInString(s.Group) > 30 {
			return ErrStoreName
		}
	}
	if old != nil && s.Name == old.Name {
		return nil
	}
	s.Name = strings.TrimSpace(s.Name)
	if s.Name == "" || utf8.RuneCountInString(s.Name) > 42 {
		return ErrStoreName
	}
	var conflict bool
	if err := d.conn.QueryRow(`SELECT EXISTS (SELECT 1 FROM stores WHERE
		(id = ? AND ?) OR (id <> ? AND trim(name) = ? COLLATE NOCASE))`, s.ID, old == nil, s.ID, s.Name).Scan(&conflict); err != nil {
		return err
	}
	if conflict {
		return ErrStoreConflict
	}
	return nil
}

func (d *DB) CreateStore(s Store) (StoreSummary, error) {
	d.mu.Lock()
	defer d.mu.Unlock()
	if s.ID == "" {
		s.ID = "store_" + rand.Text()
	} else if s.ID == "all" || s.ID == "default" || strings.TrimSpace(s.ID) != s.ID {
		return StoreSummary{}, ErrStoreID
	}
	if err := d.checkStore(&s, nil); err != nil {
		return StoreSummary{}, err
	}
	s.Authorization = strings.TrimSpace(s.Authorization)
	if s.Authorization == "" {
		s.SellerName = ""
	}
	s.applyDefaults()
	if err := d.saveStore(s, true); err != nil {
		return StoreSummary{}, err
	}
	return s.Summary(), nil
}

// A partial configuration edit must not clear omitted credentials or reset
// repricing parameters. Read, merge and save under the same lock.
func (d *DB) UpdateStore(id string, edit func(*Store) error) (Store, error) {
	d.mu.Lock()
	defer d.mu.Unlock()
	if strings.TrimSpace(id) == "" || id == "all" {
		return Store{}, ErrStoreID
	}
	current, err := d.storeByID(id)
	if err != nil {
		return Store{}, err
	}
	updated := *current
	if err := edit(&updated); err != nil {
		return Store{}, err
	}
	if updated.ID != id {
		return Store{}, ErrStoreID
	}
	updated.SellerName = current.SellerName
	updated.AntProfileID = current.AntProfileID
	updated.AntLaunchCode = current.AntLaunchCode
	if updated.Authorization != current.Authorization {
		updated.Authorization = strings.TrimSpace(updated.Authorization)
		updated.SellerName = ""
	}
	if err := d.checkStore(&updated, current); err != nil {
		return Store{}, err
	}
	if err := d.saveStore(updated, false); err != nil {
		return Store{}, err
	}
	return updated, nil
}

// Ignore a late seller lookup after the shop's authorization changed.
func (d *DB) SetSellerName(id, authorization, name string) error {
	d.mu.Lock()
	defer d.mu.Unlock()
	result, err := d.conn.Exec(`UPDATE stores SET seller_name = ? WHERE id = ? AND authorization = ?`, name, id, authorization)
	if err != nil {
		return err
	}
	n, err := result.RowsAffected()
	if err == nil && n == 0 {
		return ErrStoreID
	}
	return err
}

// SetStoreAntBrowserBinding binds one Ant Browser profile exclusively to one
// Takealot store. Empty profileID clears the binding without touching other
// store settings.
func (d *DB) SetStoreAntBrowserBinding(id, profileID, launchCode string) error {
	d.mu.Lock()
	defer d.mu.Unlock()
	if strings.TrimSpace(id) == "" || id == "all" {
		return ErrStoreID
	}
	if _, err := d.storeByID(id); err != nil {
		return err
	}
	profileID = strings.TrimSpace(profileID)
	launchCode = strings.TrimSpace(launchCode)
	if profileID == "" {
		launchCode = ""
	} else {
		var taken bool
		if err := d.conn.QueryRow(`SELECT EXISTS(SELECT 1 FROM stores WHERE id <> ? AND ant_profile_id = ?)`, id, profileID).Scan(&taken); err != nil {
			return err
		}
		if taken {
			return ErrAntProfileBound
		}
	}
	result, err := d.conn.Exec(`UPDATE stores SET ant_profile_id = ?, ant_launch_code = ?, updated_at = datetime('now', 'localtime') WHERE id = ?`, profileID, launchCode, id)
	if err != nil {
		return err
	}
	n, err := result.RowsAffected()
	if err == nil && n == 0 {
		return sql.ErrNoRows
	}
	return err
}
