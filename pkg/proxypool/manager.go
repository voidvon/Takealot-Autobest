package proxypool

import (
	"context"
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"time"

	"takealot/pkg/localstate"
)

type Manager struct {
	mu         sync.Mutex
	statePath  string
	state      poolState
	kernel     *kernelManager
	runtime    *singBoxRuntime
	refreshing map[string]uint64
	refreshSeq uint64
}

func NewManager(dataRoot string) (*Manager, error) {
	m := &Manager{
		statePath: filepath.Join(dataRoot, "proxypool.json"),
		state: poolState{
			Subscriptions: []Subscription{},
			Nodes:         []ProxyNode{},
		},
		kernel:     newKernelManager(dataRoot),
		runtime:    newSingBoxRuntime(dataRoot),
		refreshing: make(map[string]uint64),
	}
	if dataRoot == "" {
		m.statePath = ""
		return m, nil
	}
	raw, err := os.ReadFile(m.statePath)
	if os.IsNotExist(err) {
		return m, nil
	}
	if err != nil {
		return nil, fmt.Errorf("读取代理池配置失败: %w", err)
	}
	var loaded poolState
	if err := json.Unmarshal(raw, &loaded); err != nil {
		return nil, fmt.Errorf("解析代理池配置失败: %w", err)
	}
	if loaded.Subscriptions == nil {
		loaded.Subscriptions = []Subscription{}
	}
	if loaded.Nodes == nil {
		loaded.Nodes = []ProxyNode{}
	}
	loaded.SingBoxPath = strings.TrimSpace(loaded.SingBoxPath)
	m.state = loaded
	return m, nil
}

func (m *Manager) saveLocked() error {
	if m.statePath == "" {
		return nil
	}
	raw, err := json.MarshalIndent(m.state, "", "  ")
	if err != nil {
		return err
	}
	return localstate.WriteFile(m.statePath, raw, 0600)
}

func (m *Manager) Close() {
	if m != nil && m.runtime != nil {
		m.runtime.CloseAll()
	}
}

func (m *Manager) KernelStatus() KernelStatus {
	m.mu.Lock()
	customPath := m.state.SingBoxPath
	m.mu.Unlock()
	return m.kernel.Status(customPath)
}

func (m *Manager) DownloadKernel(useProxy bool, customURL string) error {
	return m.kernel.StartDownload(useProxy, customURL)
}

func (m *Manager) UpdateConfig(patch ConfigPatch) (StatusSnapshot, error) {
	m.mu.Lock()
	if patch.SingBoxPath != nil {
		m.state.SingBoxPath = strings.TrimSpace(*patch.SingBoxPath)
	}
	err := m.saveLocked()
	m.mu.Unlock()
	if err != nil {
		return StatusSnapshot{}, fmt.Errorf("保存代理池配置失败: %w", err)
	}
	return m.Status(), nil
}

func (m *Manager) Status() StatusSnapshot {
	m.mu.Lock()
	customPath := m.state.SingBoxPath
	subs := make([]Subscription, len(m.state.Subscriptions))
	copy(subs, m.state.Subscriptions)
	nodesCopy := make([]ProxyNode, len(m.state.Nodes))
	copy(nodesCopy, m.state.Nodes)
	m.mu.Unlock()

	ports := m.runtime.runningPorts()
	pubNodes := make([]PublicNode, 0, len(nodesCopy))
	for _, n := range nodesCopy {
		pubNodes = append(pubNodes, n.Public(ports[n.ID]))
	}
	return StatusSnapshot{
		SingBoxPath:   customPath,
		Kernel:        m.kernel.Status(customPath),
		Subscriptions: subs,
		Nodes:         pubNodes,
	}
}

func (m *Manager) NodeExists(nodeID string) bool {
	nodeID = strings.TrimSpace(nodeID)
	if nodeID == "" {
		return false
	}
	m.mu.Lock()
	defer m.mu.Unlock()
	for _, n := range m.state.Nodes {
		if n.ID == nodeID {
			return true
		}
	}
	return false
}

// StoreProxyLabel returns a concise human-readable proxy label for status UI
// without starting any sing-box process.
func (m *Manager) StoreProxyLabel(proxyNodeID, manualProxyURL string) string {
	nodeID := strings.TrimSpace(proxyNodeID)
	if nodeID != "" && nodeID != DirectProxyID {
		m.mu.Lock()
		for _, n := range m.state.Nodes {
			if n.ID == nodeID {
				label := n.Name
				if n.Type != "" {
					label = fmt.Sprintf("%s (%s)", n.Name, strings.ToUpper(n.Type))
				}
				m.mu.Unlock()
				return label
			}
		}
		m.mu.Unlock()
		return "代理节点已移除"
	}
	trimmed := strings.TrimSpace(manualProxyURL)
	if trimmed == "" || strings.EqualFold(trimmed, DirectProxyURL) || trimmed == DirectProxyID {
		return "直连"
	}
	return "手动代理"
}

// ResolveStoreProxy resolves a store's effective proxy endpoint. If a proxy
// pool node is assigned, it ensures that node's sing-box local mixed listener
// is running and returns http://127.0.0.1:<port>. Otherwise it returns the
// store's manual proxy URL (or empty string for direct).
func (m *Manager) ResolveStoreProxy(ctx context.Context, proxyNodeID, manualProxyURL string) (resolvedURL string, label string, err error) {
	nodeID := strings.TrimSpace(proxyNodeID)
	if nodeID == "" || nodeID == DirectProxyID {
		trimmed := strings.TrimSpace(manualProxyURL)
		if trimmed == "" || strings.EqualFold(trimmed, DirectProxyURL) || trimmed == DirectProxyID {
			return "", "直连", nil
		}
		return trimmed, "手动代理", nil
	}

	// Serialize lookup and startup with removal so a delayed lookup cannot
	// restart an already deleted node after stop has completed.
	lock := m.runtime.lockNode(nodeID)
	lock.Lock()
	defer lock.Unlock()
	m.mu.Lock()
	customPath := m.state.SingBoxPath
	var found *ProxyNode
	for i := range m.state.Nodes {
		if m.state.Nodes[i].ID == nodeID {
			cp := m.state.Nodes[i]
			found = &cp
			break
		}
	}
	m.mu.Unlock()

	if found == nil {
		return "", "代理节点已移除", fmt.Errorf("所选代理池节点不存在或已被删除，请在实例列表重新选择代理")
	}

	binPath, _ := m.kernel.FindExecutable(customPath)
	endpoint, _, err := m.runtime.ensureStartedLocked(ctx, binPath, *found)
	if err != nil {
		return "", found.Name, err
	}
	label = found.Name
	if found.Type != "" {
		label = fmt.Sprintf("%s (%s)", found.Name, strings.ToUpper(found.Type))
	}
	return endpoint, label, nil
}

// ImportSubscription imports nodes from either a remote subscription URL or
// directly pasted subscription content (Base64 URIs, plain URIs, Clash YAML, or
// sing-box JSON).
func (m *Manager) ImportSubscription(ctx context.Context, name, rawURL, rawContent string) (*ImportResult, error) {
	name = strings.TrimSpace(name)
	rawURL = strings.TrimSpace(rawURL)
	rawContent = strings.TrimSpace(rawContent)

	if rawURL == "" && rawContent == "" {
		return nil, errors.New("请填写订阅链接或粘贴代理节点内容")
	}

	content := rawContent
	if rawURL != "" {
		u, err := url.Parse(rawURL)
		if err != nil || (u.Scheme != "http" && u.Scheme != "https") || u.Host == "" {
			return nil, errors.New("订阅链接必须是有效的 http(s) 地址")
		}
		fetched, err := fetchSubscriptionContent(ctx, rawURL)
		if err != nil {
			return nil, err
		}
		content = fetched
		if name == "" {
			name = u.Hostname()
		}
	}
	if name == "" {
		name = "手动导入 " + time.Now().Format("01-02 15:04")
	}

	subID := "sub_" + randomHex(6)
	nodes, skipped, err := ParseSubscriptionContent(content, subID, name)
	if err != nil {
		return nil, err
	}

	now := nowTimestamp()
	sub := Subscription{
		ID:          subID,
		Name:        name,
		URL:         rawURL,
		NodeCount:   len(nodes),
		LastUpdated: now,
		CreatedAt:   now,
	}

	m.mu.Lock()
	m.state.Subscriptions = append([]Subscription{sub}, m.state.Subscriptions...)
	m.state.Nodes = append(m.state.Nodes, nodes...)
	err = m.saveLocked()
	m.mu.Unlock()
	if err != nil {
		return nil, fmt.Errorf("保存代理池数据失败: %w", err)
	}

	return &ImportResult{
		Subscription: sub,
		Imported:     len(nodes),
		Skipped:      skipped,
	}, nil
}

func (m *Manager) RefreshSubscription(ctx context.Context, subID string) (*ImportResult, error) {
	subID = strings.TrimSpace(subID)
	if subID == "" {
		return nil, errors.New("缺少订阅 ID")
	}

	m.mu.Lock()
	var sub Subscription
	for _, s := range m.state.Subscriptions {
		if s.ID == subID {
			sub = s
			break
		}
	}
	if sub.ID == "" {
		m.mu.Unlock()
		return nil, errors.New("订阅不存在")
	}
	if strings.TrimSpace(sub.URL) == "" {
		m.mu.Unlock()
		return nil, errors.New("该分组为手动粘贴导入，不支持远程刷新")
	}
	m.refreshSeq++
	seq := m.refreshSeq
	m.refreshing[subID] = seq
	m.mu.Unlock()
	defer func() {
		m.mu.Lock()
		if m.refreshing[subID] == seq {
			delete(m.refreshing, subID)
		}
		m.mu.Unlock()
	}()

	content, err := fetchSubscriptionContent(ctx, sub.URL)
	if err != nil {
		m.mu.Lock()
		if m.refreshing[subID] != seq {
			m.mu.Unlock()
			return nil, errors.New("订阅已变更，已丢弃过期刷新结果")
		}
		for i := range m.state.Subscriptions {
			if m.state.Subscriptions[i].ID == subID {
				m.state.Subscriptions[i].LastError = err.Error()
				break
			}
		}
		_ = m.saveLocked()
		m.mu.Unlock()
		return nil, err
	}

	parsed, skipped, err := ParseSubscriptionContent(content, sub.ID, sub.Name)
	if err != nil {
		return nil, err
	}

	var removedIDs []string
	m.mu.Lock()
	if m.refreshing[subID] != seq {
		m.mu.Unlock()
		return nil, errors.New("订阅已变更，已丢弃过期刷新结果")
	}
	// Keep existing assignments, including IDs issued before outbound-aware
	// parsing. Never let a different route inherit an ID by list position.
	previous := make(map[string][]ProxyNode)
	oldIDs := make(map[string]bool)
	remaining := make([]ProxyNode, 0, len(m.state.Nodes))
	for _, n := range m.state.Nodes {
		if n.SubscriptionID == subID {
			key := nodeIdentity(n)
			previous[key] = append(previous[key], n)
			oldIDs[n.ID] = true
		} else {
			remaining = append(remaining, n)
		}
	}
	for i := range parsed {
		key := nodeIdentity(parsed[i])
		if matches := previous[key]; len(matches) > 0 {
			prev := matches[0]
			previous[key] = matches[1:]
			parsed[i].ID = prev.ID
			parsed[i].LatencyMs = prev.LatencyMs
			parsed[i].LastTestedAt = prev.LastTestedAt
			parsed[i].TestError = prev.TestError
		} else if oldIDs[parsed[i].ID] {
			// A removed duplicate may have left a gap in the occurrence numbers.
			parsed[i].ID = "node_" + randomHex(16)
		}
	}
	for _, unmatched := range previous {
		for _, old := range unmatched {
			removedIDs = append(removedIDs, old.ID)
		}
	}

	m.state.Nodes = append(remaining, parsed...)
	now := nowTimestamp()
	for i := range m.state.Subscriptions {
		if m.state.Subscriptions[i].ID == subID {
			m.state.Subscriptions[i].NodeCount = len(parsed)
			m.state.Subscriptions[i].LastUpdated = now
			m.state.Subscriptions[i].LastError = ""
			sub = m.state.Subscriptions[i]
			break
		}
	}
	saveErr := m.saveLocked()
	m.mu.Unlock()

	for _, id := range removedIDs {
		m.runtime.stop(id)
	}
	if saveErr != nil {
		return nil, fmt.Errorf("保存刷新结果失败: %w", saveErr)
	}
	return &ImportResult{
		Subscription: sub,
		Imported:     len(parsed),
		Skipped:      skipped,
	}, nil
}

func (m *Manager) DeleteSubscription(subID string) error {
	subID = strings.TrimSpace(subID)
	if subID == "" {
		return errors.New("缺少订阅 ID")
	}
	var removedNodeIDs []string
	m.mu.Lock()
	found := false
	nextSubs := make([]Subscription, 0, len(m.state.Subscriptions))
	for _, s := range m.state.Subscriptions {
		if s.ID == subID {
			found = true
			continue
		}
		nextSubs = append(nextSubs, s)
	}
	if !found {
		m.mu.Unlock()
		return errors.New("订阅不存在")
	}
	nextNodes := make([]ProxyNode, 0, len(m.state.Nodes))
	for _, n := range m.state.Nodes {
		if n.SubscriptionID == subID {
			removedNodeIDs = append(removedNodeIDs, n.ID)
			continue
		}
		nextNodes = append(nextNodes, n)
	}
	delete(m.refreshing, subID)
	m.state.Subscriptions = nextSubs
	m.state.Nodes = nextNodes
	err := m.saveLocked()
	m.mu.Unlock()

	for _, id := range removedNodeIDs {
		m.runtime.stop(id)
	}
	return err
}

func (m *Manager) DeleteNode(nodeID string) error {
	nodeID = strings.TrimSpace(nodeID)
	if nodeID == "" {
		return errors.New("缺少节点 ID")
	}
	m.mu.Lock()
	found := false
	var subID string
	nextNodes := make([]ProxyNode, 0, len(m.state.Nodes))
	for _, n := range m.state.Nodes {
		if n.ID == nodeID {
			found = true
			subID = n.SubscriptionID
			continue
		}
		nextNodes = append(nextNodes, n)
	}
	if !found {
		m.mu.Unlock()
		return errors.New("代理节点不存在")
	}
	m.state.Nodes = nextNodes
	if subID != "" {
		delete(m.refreshing, subID)
		count := 0
		for _, n := range nextNodes {
			if n.SubscriptionID == subID {
				count++
			}
		}
		for i := range m.state.Subscriptions {
			if m.state.Subscriptions[i].ID == subID {
				m.state.Subscriptions[i].NodeCount = count
				break
			}
		}
	}
	err := m.saveLocked()
	m.mu.Unlock()

	m.runtime.stop(nodeID)
	return err
}

func (m *Manager) TestNodes(ctx context.Context, nodeID, subscriptionID string) ([]NodeTestResult, error) {
	m.mu.Lock()
	customPath := m.state.SingBoxPath
	targets := make([]ProxyNode, 0)
	for _, n := range m.state.Nodes {
		if nodeID != "" && n.ID != nodeID {
			continue
		}
		if subscriptionID != "" && n.SubscriptionID != subscriptionID {
			continue
		}
		targets = append(targets, n)
	}
	m.mu.Unlock()

	if len(targets) == 0 {
		return nil, errors.New("没有找到可测速的代理节点")
	}

	binPath, _ := m.kernel.FindExecutable(customPath)
	results := make([]NodeTestResult, len(targets))
	sem := make(chan struct{}, 5)
	var wg sync.WaitGroup

	for i, node := range targets {
		wg.Add(1)
		go func(idx int, n ProxyNode) {
			defer wg.Done()
			select {
			case sem <- struct{}{}:
				defer func() { <-sem }()
			case <-ctx.Done():
				results[idx] = NodeTestResult{NodeID: n.ID, Name: n.Name, OK: false, LatencyMs: -1, Error: "测速已取消"}
				return
			}
			ms, err := m.runtime.testNode(ctx, binPath, n)
			res := NodeTestResult{
				NodeID:    n.ID,
				Name:      n.Name,
				OK:        err == nil && ms > 0,
				LatencyMs: ms,
			}
			if err != nil {
				res.Error = err.Error()
			}
			results[idx] = res
		}(i, node)
	}
	wg.Wait()

	now := nowTimestamp()
	resByID := make(map[string]NodeTestResult, len(results))
	for _, r := range results {
		resByID[r.NodeID] = r
	}

	m.mu.Lock()
	for i := range m.state.Nodes {
		if r, ok := resByID[m.state.Nodes[i].ID]; ok {
			m.state.Nodes[i].LatencyMs = r.LatencyMs
			m.state.Nodes[i].LastTestedAt = now
			m.state.Nodes[i].TestError = r.Error
		}
	}
	_ = m.saveLocked()
	m.mu.Unlock()

	return results, nil
}

func fetchSubscriptionContent(ctx context.Context, subURL string) (string, error) {
	client := &http.Client{
		Timeout: 25 * time.Second,
		Transport: &http.Transport{
			Proxy:                 http.ProxyFromEnvironment,
			ResponseHeaderTimeout: 20 * time.Second,
		},
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, subURL, nil)
	if err != nil {
		return "", err
	}
	req.Header.Set("User-Agent", "sing-box/1.11.4 clash.meta v2rayN")
	req.Header.Set("Accept", "*/*")

	resp, err := client.Do(req)
	if err != nil {
		return "", fmt.Errorf("拉取订阅失败: %w", err)
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		return "", fmt.Errorf("订阅服务器返回 HTTP %d", resp.StatusCode)
	}
	body, err := io.ReadAll(io.LimitReader(resp.Body, 8*1024*1024+1))
	if err != nil {
		return "", fmt.Errorf("读取订阅内容失败: %w", err)
	}
	if len(body) > 8*1024*1024 {
		return "", errors.New("订阅内容超过 8MB 上限")
	}
	return string(body), nil
}

func randomHex(nBytes int) string {
	buf := make([]byte, nBytes)
	_, _ = rand.Read(buf)
	return hex.EncodeToString(buf)
}
