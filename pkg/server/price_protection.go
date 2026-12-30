package server

import (
	"fmt"
	"strings"

	"takealot/pkg/api"
)

// Resolve the identity outside the transport queue. The guard must only read
// local data since it runs while holding the store's request slot.
func (s *Server) manualPriceGuard(storeID string, client *api.Client, offerID, tsin string, price int) (func() bool, error) {
	if price <= 0 {
		return nil, fmt.Errorf("实际售价必须是大于 0 的整数")
	}
	if s.db == nil {
		return nil, fmt.Errorf("无法读取已保存的价格保护配置")
	}
	tsin = strings.TrimSpace(tsin)
	if tsin == "" {
		count, err := s.db.CountStoreTargets(storeID)
		if err != nil {
			return nil, fmt.Errorf("读取价格保护配置失败: %w", err)
		}
		if count == 0 {
			// A floor may be added while an Offer-ID-only request is waiting.
			return func() bool {
				n, err := s.db.CountStoreTargets(storeID)
				return err == nil && n == 0
			}, nil
		}
		offer, err := client.GetOfficialSingleOffer(offerID)
		if err != nil {
			return nil, fmt.Errorf("无法确认商品规格，未提交改价: %w", err)
		}
		tsin = api.AnyToString(offer["tsin_id"])
		if tsin == "" || tsin == "0" {
			return nil, fmt.Errorf("无法确认商品 TSIN，未提交改价")
		}
	}
	if err := s.validateSellingPrice(storeID, tsin, price); err != nil {
		return nil, err
	}
	return func() bool { return s.validateSellingPrice(storeID, tsin, price) == nil }, nil
}

func (s *Server) validateSellingPrice(storeID, tsin string, price int) error {
	targets, err := s.db.LoadStoreTargets(storeID)
	if err != nil {
		return fmt.Errorf("读取价格保护配置失败: %w", err)
	}
	canonical := false
	for key := range targets {
		if strings.HasPrefix(key, tsin+"/") {
			canonical = true
			break
		}
	}
	for key, target := range targets {
		if (!strings.HasPrefix(key, tsin+"/") && key != tsin) || (key == tsin && canonical) {
			continue
		}
		if target.MinPrice > 0 && price < target.MinPrice {
			return fmt.Errorf("实际售价 R%d 低于该规格已保存的防亏底价 R%d，请在自动竞价中核对价格配置", price, target.MinPrice)
		}
		if target.MaxPrice > 0 && price > target.MaxPrice {
			return fmt.Errorf("实际售价 R%d 高于该规格已保存的封顶价 R%d，请在自动竞价中核对价格配置", price, target.MaxPrice)
		}
	}
	return nil
}
