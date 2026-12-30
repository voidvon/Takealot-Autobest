package proxypool

import "time"

const (
	DirectProxyID  = "__direct__"
	DirectProxyURL = "direct://"
)

type KernelStatus struct {
	Installed      bool   `json:"installed"`
	ExecutablePath string `json:"executable_path,omitempty"`
	Version        string `json:"version,omitempty"`
	Platform       string `json:"platform"`
	Status         string `json:"status"` // idle | checking | downloading | extracting | ready | error
	Percent        int    `json:"percent"`
	Downloaded     int64  `json:"downloaded"`
	Total          int64  `json:"total"`
	Speed          string `json:"speed,omitempty"`
	Message        string `json:"message,omitempty"`
	Error          string `json:"error,omitempty"`
}

type Subscription struct {
	ID          string `json:"id"`
	Name        string `json:"name"`
	URL         string `json:"url,omitempty"`
	NodeCount   int    `json:"node_count"`
	LastUpdated string `json:"last_updated,omitempty"`
	LastError   string `json:"last_error,omitempty"`
	CreatedAt   string `json:"created_at"`
}

// ProxyNode holds the full sing-box outbound definition (including credentials)
// on disk. Never serialize ProxyNode directly to public API responses; expose
// PublicNode instead.
type ProxyNode struct {
	ID               string         `json:"id"`
	SubscriptionID   string         `json:"subscription_id"`
	SubscriptionName string         `json:"subscription_name"`
	Name             string         `json:"name"`
	Type             string         `json:"type"`
	Server           string         `json:"server"`
	Port             int            `json:"port"`
	LatencyMs        int            `json:"latency_ms"` // 0 = untested, -1 = failed, >0 = ms
	LastTestedAt     string         `json:"last_tested_at,omitempty"`
	TestError        string         `json:"test_error,omitempty"`
	Outbound         map[string]any `json:"outbound"`
}

type PublicNode struct {
	ID               string `json:"id"`
	SubscriptionID   string `json:"subscription_id"`
	SubscriptionName string `json:"subscription_name"`
	Name             string `json:"name"`
	Type             string `json:"type"`
	Server           string `json:"server"`
	Port             int    `json:"port"`
	LatencyMs        int    `json:"latency_ms"`
	LastTestedAt     string `json:"last_tested_at,omitempty"`
	TestError        string `json:"test_error,omitempty"`
	Running          bool   `json:"running"`
	LocalPort        int    `json:"local_port,omitempty"`
}

func (n ProxyNode) Public(localPort int) PublicNode {
	return PublicNode{
		ID:               n.ID,
		SubscriptionID:   n.SubscriptionID,
		SubscriptionName: n.SubscriptionName,
		Name:             n.Name,
		Type:             n.Type,
		Server:           n.Server,
		Port:             n.Port,
		LatencyMs:        n.LatencyMs,
		LastTestedAt:     n.LastTestedAt,
		TestError:        n.TestError,
		Running:          localPort > 0,
		LocalPort:        localPort,
	}
}

type ConfigPatch struct {
	SingBoxPath *string `json:"singbox_path"`
}

type StatusSnapshot struct {
	SingBoxPath   string         `json:"singbox_path"`
	Kernel        KernelStatus   `json:"kernel"`
	Subscriptions []Subscription `json:"subscriptions"`
	Nodes         []PublicNode   `json:"nodes"`
}

type ImportResult struct {
	Subscription Subscription `json:"subscription"`
	Imported     int          `json:"imported"`
	Skipped      int          `json:"skipped"`
}

type NodeTestResult struct {
	NodeID    string `json:"node_id"`
	Name      string `json:"name"`
	OK        bool   `json:"ok"`
	LatencyMs int    `json:"latency_ms"`
	Error     string `json:"error,omitempty"`
}

type poolState struct {
	SingBoxPath   string         `json:"singbox_path"`
	Subscriptions []Subscription `json:"subscriptions"`
	Nodes         []ProxyNode    `json:"nodes"`
}

func nowTimestamp() string {
	return time.Now().Format("2006-01-02 15:04:05")
}
