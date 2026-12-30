package proxypool

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/url"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"sync"
	"syscall"
	"time"
)

const defaultProbeURL = "https://cp.cloudflare.com/generate_204"

type runningNode struct {
	mu         sync.Mutex
	nodeID     string
	configHash string
	configPath string
	localPort  int
	cmd        *exec.Cmd
	exited     chan struct{}
	running    bool
	lastError  string
}

type singBoxRuntime struct {
	mu       sync.Mutex
	dataRoot string
	nodes    map[string]*runningNode
	nodeLock map[string]*sync.Mutex
	probeURL string
}

func newSingBoxRuntime(dataRoot string) *singBoxRuntime {
	return &singBoxRuntime{
		dataRoot: dataRoot,
		nodes:    make(map[string]*runningNode),
		nodeLock: make(map[string]*sync.Mutex),
		probeURL: defaultProbeURL,
	}
}

func (r *singBoxRuntime) lockNode(nodeID string) *sync.Mutex {
	r.mu.Lock()
	defer r.mu.Unlock()
	l, ok := r.nodeLock[nodeID]
	if !ok {
		l = &sync.Mutex{}
		r.nodeLock[nodeID] = l
	}
	return l
}

func (r *singBoxRuntime) runtimeDir() string {
	if r.dataRoot == "" {
		return filepath.Join(os.TempDir(), "takealot-singbox")
	}
	return filepath.Join(r.dataRoot, "singbox", "runtime")
}

func (r *singBoxRuntime) runningPorts() map[string]int {
	r.mu.Lock()
	defer r.mu.Unlock()
	out := make(map[string]int, len(r.nodes))
	for id, inst := range r.nodes {
		inst.mu.Lock()
		if inst.running && inst.localPort > 0 {
			out[id] = inst.localPort
		}
		inst.mu.Unlock()
	}
	return out
}

func (r *singBoxRuntime) ensureStarted(ctx context.Context, singBoxBin string, node ProxyNode) (endpoint string, startedNew bool, err error) {
	lock := r.lockNode(node.ID)
	lock.Lock()
	defer lock.Unlock()
	return r.ensureStartedLocked(ctx, singBoxBin, node)
}

func (r *singBoxRuntime) ensureStartedLocked(ctx context.Context, singBoxBin string, node ProxyNode) (endpoint string, startedNew bool, err error) {
	if strings.TrimSpace(singBoxBin) == "" {
		// Allow plain HTTP/SOCKS nodes even before sing-box is installed.
		if direct, ok := directProxyURLFromNode(node); ok {
			return direct, false, nil
		}
		return "", false, errors.New("尚未安装 sing-box 内核，请在管理中心「代理池」中点击一键下载内核")
	}

	cfgHash := outboundFingerprint(node.Outbound)

	r.mu.Lock()
	existing := r.nodes[node.ID]
	r.mu.Unlock()

	if existing != nil {
		existing.mu.Lock()
		alive := existing.running && existing.localPort > 0
		sameCfg := existing.configHash == cfgHash
		port := existing.localPort
		existing.mu.Unlock()

		if alive && sameCfg && tcpPortReachable(port, 400*time.Millisecond) {
			return fmt.Sprintf("http://127.0.0.1:%d", port), false, nil
		}
		r.stopLocked(node.ID)
	}

	localPort, err := allocateLoopbackPort()
	if err != nil {
		return "", false, fmt.Errorf("分配 sing-box 本地端口失败: %w", err)
	}

	cfgBytes, err := buildSingBoxConfigJSON(localPort, node.Outbound)
	if err != nil {
		return "", false, fmt.Errorf("生成 sing-box 节点配置失败: %w", err)
	}

	dir := r.runtimeDir()
	if err := os.MkdirAll(dir, 0700); err != nil {
		return "", false, fmt.Errorf("创建 sing-box 运行目录失败: %w", err)
	}
	cfgPath := filepath.Join(dir, fmt.Sprintf("%s_%d.json", sanitizeFileToken(node.ID), localPort))
	if err := os.WriteFile(cfgPath, cfgBytes, 0600); err != nil {
		return "", false, fmt.Errorf("写入 sing-box 配置失败: %w", err)
	}

	cmd := exec.Command(singBoxBin, "run", "-c", cfgPath)
	var stderrBuf limitedBuffer
	cmd.Stderr = &stderrBuf
	cmd.Stdout = &stderrBuf

	if err := cmd.Start(); err != nil {
		_ = os.Remove(cfgPath)
		return "", false, fmt.Errorf("启动 sing-box 内核失败: %w", err)
	}

	inst := &runningNode{
		nodeID:     node.ID,
		configHash: cfgHash,
		configPath: cfgPath,
		localPort:  localPort,
		cmd:        cmd,
		exited:     make(chan struct{}),
		running:    true,
	}

	r.mu.Lock()
	r.nodes[node.ID] = inst
	r.mu.Unlock()

	go func() {
		waitErr := cmd.Wait()
		inst.mu.Lock()
		inst.running = false
		inst.localPort = 0
		if waitErr != nil && inst.lastError == "" {
			inst.lastError = waitErr.Error()
		}
		inst.mu.Unlock()
		_ = os.Remove(cfgPath)
		close(inst.exited)
	}()

	if err := waitTCPReady(ctx, localPort, inst.exited, 6*time.Second); err != nil {
		r.stopLocked(node.ID)
		detail := strings.TrimSpace(stderrBuf.String())
		if detail != "" {
			return "", false, fmt.Errorf("sing-box 节点 [%s] 启动失败: %v (%s)", node.Name, err, detail)
		}
		return "", false, fmt.Errorf("sing-box 节点 [%s] 启动失败: %w", node.Name, err)
	}

	return fmt.Sprintf("http://127.0.0.1:%d", localPort), true, nil
}

func (r *singBoxRuntime) stop(nodeID string) {
	lock := r.lockNode(nodeID)
	lock.Lock()
	defer lock.Unlock()
	r.stopLocked(nodeID)
}

func (r *singBoxRuntime) stopLocked(nodeID string) {
	r.mu.Lock()
	inst := r.nodes[nodeID]
	delete(r.nodes, nodeID)
	r.mu.Unlock()

	if inst == nil {
		return
	}
	inst.mu.Lock()
	cmd := inst.cmd
	running := inst.running
	exited := inst.exited
	cfgPath := inst.configPath
	inst.mu.Unlock()

	if running && cmd != nil && cmd.Process != nil {
		if runtime.GOOS == "windows" {
			_ = cmd.Process.Kill()
		} else {
			_ = cmd.Process.Signal(syscall.SIGTERM)
		}
		select {
		case <-exited:
		case <-time.After(2 * time.Second):
			_ = cmd.Process.Kill()
			select {
			case <-exited:
			case <-time.After(1 * time.Second):
			}
		}
	}
	if cfgPath != "" {
		_ = os.Remove(cfgPath)
	}
}

func (r *singBoxRuntime) CloseAll() {
	r.mu.Lock()
	ids := make([]string, 0, len(r.nodes))
	for id := range r.nodes {
		ids = append(ids, id)
	}
	r.mu.Unlock()
	for _, id := range ids {
		r.stop(id)
	}
}

func (r *singBoxRuntime) testNode(ctx context.Context, singBoxBin string, node ProxyNode) (latencyMs int, err error) {
	// A probe owns its process. A production request can start the same
	// outbound concurrently without inheriting the probe's cleanup.
	node.ID = "probe_" + randomHex(12)
	defer func() {
		r.stop(node.ID)
		r.mu.Lock()
		delete(r.nodeLock, node.ID)
		r.mu.Unlock()
	}()
	endpoint, _, err := r.ensureStarted(ctx, singBoxBin, node)
	if err != nil {
		return -1, err
	}

	proxyURL, err := url.Parse(endpoint)
	if err != nil {
		return -1, err
	}
	tr := &http.Transport{
		Proxy:                 http.ProxyURL(proxyURL),
		DisableKeepAlives:     true,
		TLSHandshakeTimeout:   8 * time.Second,
		ResponseHeaderTimeout: 8 * time.Second,
	}
	defer tr.CloseIdleConnections()

	probeCtx, cancel := context.WithTimeout(ctx, 10*time.Second)
	defer cancel()

	client := &http.Client{Transport: tr, Timeout: 10 * time.Second}
	probeTarget := r.probeURL
	if probeTarget == "" {
		probeTarget = defaultProbeURL
	}
	req, err := http.NewRequestWithContext(probeCtx, http.MethodGet, probeTarget, nil)
	if err != nil {
		return -1, err
	}
	req.Header.Set("User-Agent", "Takealot-Autobest/1.0")

	start := time.Now()
	resp, err := client.Do(req)
	if err != nil {
		return -1, fmt.Errorf("连接超时或节点不可达: %w", err)
	}
	_, _ = io.Copy(io.Discard, io.LimitReader(resp.Body, 4096))
	_ = resp.Body.Close()

	if resp.StatusCode >= 400 {
		return -1, fmt.Errorf("探测返回 HTTP %d", resp.StatusCode)
	}
	ms := int(time.Since(start).Milliseconds())
	if ms < 1 {
		ms = 1
	}
	return ms, nil
}

func buildSingBoxConfigJSON(localPort int, outbound map[string]any) ([]byte, error) {
	if len(outbound) == 0 {
		return nil, errors.New("节点出站配置为空")
	}
	ob := cloneMap(outbound)
	ob["tag"] = "proxy"
	cfg := map[string]any{
		"log": map[string]any{
			"level":     "warn",
			"timestamp": false,
		},
		"inbounds": []map[string]any{
			{
				"type":        "mixed",
				"tag":         "mixed-in",
				"listen":      "127.0.0.1",
				"listen_port": localPort,
			},
		},
		"outbounds": []map[string]any{ob},
		"route": map[string]any{
			"final": "proxy",
		},
	}
	return json.MarshalIndent(cfg, "", "  ")
}

func directProxyURLFromNode(node ProxyNode) (string, bool) {
	if node.Outbound == nil {
		return "", false
	}
	typ := strings.ToLower(strings.TrimSpace(asString(node.Outbound["type"])))
	server := strings.TrimSpace(asString(node.Outbound["server"]))
	port := asInt(node.Outbound["server_port"])
	if server == "" || port <= 0 {
		return "", false
	}
	var scheme string
	switch typ {
	case "http":
		scheme = "http"
		if tlsObj := asMap(node.Outbound["tls"]); tlsObj != nil && asBool(tlsObj["enabled"]) {
			scheme = "https"
		}
	case "socks":
		scheme = "socks5"
	default:
		return "", false
	}
	u := &url.URL{
		Scheme: scheme,
		Host:   net.JoinHostPort(server, fmt.Sprintf("%d", port)),
	}
	user := asString(node.Outbound["username"])
	pass := asString(node.Outbound["password"])
	if user != "" || pass != "" {
		u.User = url.UserPassword(user, pass)
	}
	return u.String(), true
}

func outboundFingerprint(outbound map[string]any) string {
	raw, _ := json.Marshal(outbound)
	sum := sha256.Sum256(raw)
	return hex.EncodeToString(sum[:])
}

func allocateLoopbackPort() (int, error) {
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		return 0, err
	}
	defer ln.Close()
	return ln.Addr().(*net.TCPAddr).Port, nil
}

func tcpPortReachable(port int, timeout time.Duration) bool {
	conn, err := net.DialTimeout("tcp", fmt.Sprintf("127.0.0.1:%d", port), timeout)
	if err != nil {
		return false
	}
	_ = conn.Close()
	return true
}

func waitTCPReady(ctx context.Context, port int, exited <-chan struct{}, timeout time.Duration) error {
	deadline := time.Now().Add(timeout)
	for {
		select {
		case <-ctx.Done():
			return ctx.Err()
		case <-exited:
			return errors.New("sing-box 进程已提前退出")
		default:
		}
		if tcpPortReachable(port, 250*time.Millisecond) {
			return nil
		}
		if time.Now().After(deadline) {
			return errors.New("等待本地代理端口就绪超时")
		}
		select {
		case <-ctx.Done():
			return ctx.Err()
		case <-exited:
			return errors.New("sing-box 进程已提前退出")
		case <-time.After(80 * time.Millisecond):
		}
	}
}

func sanitizeFileToken(v string) string {
	var b strings.Builder
	for _, r := range v {
		if (r >= 'a' && r <= 'z') || (r >= 'A' && r <= 'Z') || (r >= '0' && r <= '9') || r == '_' || r == '-' {
			b.WriteRune(r)
		}
	}
	if b.Len() == 0 {
		return "node"
	}
	return b.String()
}

type limitedBuffer struct {
	mu  sync.Mutex
	buf bytes.Buffer
}

func (b *limitedBuffer) Write(p []byte) (int, error) {
	b.mu.Lock()
	defer b.mu.Unlock()
	const maxBytes = 4096
	if b.buf.Len() < maxBytes {
		rem := maxBytes - b.buf.Len()
		if len(p) > rem {
			b.buf.Write(p[:rem])
		} else {
			b.buf.Write(p)
		}
	}
	return len(p), nil
}

func (b *limitedBuffer) String() string {
	b.mu.Lock()
	defer b.mu.Unlock()
	return b.buf.String()
}
