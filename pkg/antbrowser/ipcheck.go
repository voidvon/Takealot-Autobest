package antbrowser

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"strings"
	"time"

	"takealot/pkg/api"
)

type IPCheckResult struct {
	StoreID     string `json:"store_id"`
	IP          string `json:"ip"`
	Country     string `json:"country,omitempty"`
	CountryCode string `json:"country_code,omitempty"`
	Region      string `json:"region,omitempty"`
	City        string `json:"city,omitempty"`
	ISP         string `json:"isp,omitempty"`
	Timezone    string `json:"timezone,omitempty"`
	ProxyLabel  string `json:"proxy_label"`
	LatencyMs   int    `json:"latency_ms"`
}

type ipProbeEndpoint struct {
	url   string
	parse func(body []byte, out *IPCheckResult) bool
}

var defaultIPProbeEndpoints = []ipProbeEndpoint{
	{
		url: "https://ipwho.is/",
		parse: func(body []byte, out *IPCheckResult) bool {
			var doc struct {
				Success     bool   `json:"success"`
				IP          string `json:"ip"`
				Country     string `json:"country"`
				CountryCode string `json:"country_code"`
				Region      string `json:"region"`
				City        string `json:"city"`
				Connection  struct {
					ISP string `json:"isp"`
					Org string `json:"org"`
				} `json:"connection"`
				Timezone struct {
					ID string `json:"id"`
				} `json:"timezone"`
			}
			if err := json.Unmarshal(body, &doc); err != nil || !doc.Success || strings.TrimSpace(doc.IP) == "" {
				return false
			}
			out.IP = strings.TrimSpace(doc.IP)
			out.Country = strings.TrimSpace(doc.Country)
			out.CountryCode = strings.TrimSpace(doc.CountryCode)
			out.Region = strings.TrimSpace(doc.Region)
			out.City = strings.TrimSpace(doc.City)
			out.ISP = firstNonEmpty(doc.Connection.ISP, doc.Connection.Org)
			out.Timezone = strings.TrimSpace(doc.Timezone.ID)
			return true
		},
	},
	{
		url: "https://ipinfo.io/json",
		parse: func(body []byte, out *IPCheckResult) bool {
			var doc struct {
				IP       string `json:"ip"`
				Country  string `json:"country"`
				Region   string `json:"region"`
				City     string `json:"city"`
				Org      string `json:"org"`
				Timezone string `json:"timezone"`
			}
			if err := json.Unmarshal(body, &doc); err != nil || strings.TrimSpace(doc.IP) == "" {
				return false
			}
			out.IP = strings.TrimSpace(doc.IP)
			out.CountryCode = strings.TrimSpace(doc.Country)
			out.Country = strings.TrimSpace(doc.Country)
			out.Region = strings.TrimSpace(doc.Region)
			out.City = strings.TrimSpace(doc.City)
			out.ISP = strings.TrimSpace(doc.Org)
			out.Timezone = strings.TrimSpace(doc.Timezone)
			return true
		},
	},
	{
		url: "https://api.ipify.org?format=json",
		parse: func(body []byte, out *IPCheckResult) bool {
			var doc struct {
				IP string `json:"ip"`
			}
			if err := json.Unmarshal(body, &doc); err != nil || strings.TrimSpace(doc.IP) == "" {
				return false
			}
			out.IP = strings.TrimSpace(doc.IP)
			return true
		},
	},
}

// CheckStoreIP verifies the store's actual egress IP and geolocation through
// the exact same resolved proxy (sing-box node / manual proxy / direct) used
// by its fingerprint browser instance. It fails closed if the proxy is broken.
func (m *Manager) CheckStoreIP(ctx context.Context, store StoreRef) (*IPCheckResult, error) {
	if strings.TrimSpace(store.ID) == "" || store.ID == "all" {
		return nil, errors.New("请选择有效的店铺")
	}

	resolvedProxy, err := m.ResolveStoreProxy(ctx, store)
	if err != nil {
		return nil, err
	}

	m.mu.Lock()
	labeler := m.proxyLabeler
	m.mu.Unlock()
	proxyLabel := embeddedProxyLabel(store.ProxyURL)
	if labeler != nil {
		proxyLabel = labeler(store.ProxyNodeID, store.ProxyURL)
	}

	endpoints := m.ipProbeEndpoints
	if len(endpoints) == 0 {
		endpoints = defaultIPProbeEndpoints
	}

	var lastErr error
	for _, ep := range endpoints {
		reqCtx, cancel := context.WithTimeout(ctx, 10*time.Second)
		req, err := http.NewRequestWithContext(reqCtx, http.MethodGet, ep.url, nil)
		if err != nil {
			cancel()
			lastErr = err
			continue
		}
		req.Header.Set("User-Agent", "Takealot-Autobest/1.0")
		req.Header.Set("Accept", "application/json")

		start := time.Now()
		resp, err := api.DoWithProxy(resolvedProxy, req)
		if err != nil {
			cancel()
			lastErr = err
			continue
		}
		body, readErr := io.ReadAll(io.LimitReader(resp.Body, 256*1024))
		_ = resp.Body.Close()
		cancel()
		if readErr != nil {
			lastErr = readErr
			continue
		}
		if resp.StatusCode != http.StatusOK {
			lastErr = fmt.Errorf("IP 检测接口返回 HTTP %d", resp.StatusCode)
			continue
		}
		res := &IPCheckResult{
			StoreID:    store.ID,
			ProxyLabel: proxyLabel,
			LatencyMs:  max(1, int(time.Since(start).Milliseconds())),
		}
		if ep.parse(body, res) {
			return res, nil
		}
		lastErr = errors.New("无法解析出口 IP 响应")
	}
	if lastErr == nil {
		lastErr = errors.New("出口 IP 检测失败")
	}
	return nil, fmt.Errorf("出口 IP 检测失败: %w", lastErr)
}
