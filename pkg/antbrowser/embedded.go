package antbrowser

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/binary"
	"errors"
	"fmt"
	"net"
	"net/url"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strconv"
	"strings"
	"sync"
	"syscall"
	"time"
)

type embeddedInstance struct {
	mu          sync.Mutex
	storeID     string
	profileID   string
	profileName string
	launchCode  string
	seed        uint32
	userDataDir string
	proxyURL    string
	proxyNodeID string
	cmd         *exec.Cmd
	pid         int
	debugPort   int
	bridge      *proxyBridge
	exited      chan struct{}
	running     bool
	lastError   string
}

type embeddedRuntime struct {
	mu        sync.Mutex
	dataRoot  string
	instances map[string]*embeddedInstance
	testStart func(ctx context.Context, chromePath string, store StoreRef, startURLs []string, forceRestart, openTabsIfRunning bool, saveBinding BindCallback) (*LaunchResult, error)
}

func newEmbeddedRuntime(dataRoot string) *embeddedRuntime {
	return &embeddedRuntime{
		dataRoot:  dataRoot,
		instances: make(map[string]*embeddedInstance),
	}
}

func EmbeddedProfileID(storeID string) string {
	return "emb_" + StoreHash(storeID)[:16]
}

func EmbeddedLaunchCode(storeID string) string {
	return "FP_" + strings.ToUpper(StoreHash(storeID)[:8])
}

func DeterministicFingerprintSeed(storeID string) uint32 {
	sum := sha256.Sum256([]byte("takealot-fingerprint-seed:" + storeID))
	val := binary.BigEndian.Uint32(sum[:4])
	if val < 100000 {
		val += 100000
	}
	return val
}

type DeviceProfile struct {
	WindowWidth  int
	WindowHeight int
	CPUCores     int
}

func (d DeviceProfile) Summary() string {
	return fmt.Sprintf("%d×%d · %d核", d.WindowWidth, d.WindowHeight, d.CPUCores)
}

var deviceWindowPresets = [][2]int{
	{1366, 768},
	{1440, 900},
	{1440, 960},
	{1536, 864},
	{1600, 900},
	{1680, 1050},
	{1920, 1080},
}

var deviceCPUPresets = []int{4, 6, 8, 10, 12, 16}

// DeterministicDeviceProfile assigns each store a fixed, realistic desktop
// viewport and CPU core count so multiple store instances do not look uniform
// without requiring any manual fingerprint tuning.
func DeterministicDeviceProfile(storeID string) DeviceProfile {
	sum := sha256.Sum256([]byte("takealot-device-profile:" + storeID))
	win := deviceWindowPresets[int(binary.BigEndian.Uint32(sum[0:4]))%len(deviceWindowPresets)]
	cpu := deviceCPUPresets[int(binary.BigEndian.Uint32(sum[4:8]))%len(deviceCPUPresets)]
	return DeviceProfile{
		WindowWidth:  win[0],
		WindowHeight: win[1],
		CPUCores:     cpu,
	}
}

func (e *embeddedRuntime) profileDir(storeID string) string {
	return filepath.Join(e.dataRoot, "browser-profiles", "store_"+StoreHash(storeID)[:16])
}

func (e *embeddedRuntime) get(storeID string) *embeddedInstance {
	e.mu.Lock()
	defer e.mu.Unlock()
	return e.instances[storeID]
}

// Each launch owns a distinct instance, even when the OS recycles the port.
func (e *embeddedRuntime) current(storeID string, inst *embeddedInstance, port int) bool {
	if inst == nil || port <= 0 || e.get(storeID) != inst {
		return false
	}
	inst.mu.Lock()
	defer inst.mu.Unlock()
	return inst.storeID == storeID && inst.running && inst.debugPort == port
}

func (e *embeddedRuntime) snapshot(stores []StoreRef, kernel KernelStatus, labeler ProxyLabelerFunc) StatusSnapshot {
	snap := StatusSnapshot{
		Connected: kernel.Installed,
		Kernel:    &kernel,
		Stores:    make(map[string]StoreStatus, len(stores)),
	}
	if !kernel.Installed {
		snap.Error = "尚未安装内置指纹浏览器内核（Fingerprint Chromium），请点击「一键下载内核」自动安装"
	}

	e.mu.Lock()
	runningCopy := make(map[string]*embeddedInstance, len(e.instances))
	for id, inst := range e.instances {
		runningCopy[id] = inst
	}
	e.mu.Unlock()

	for _, st := range stores {
		pid := EmbeddedProfileID(st.ID)
		code := EmbeddedLaunchCode(st.ID)
		dir := e.profileDir(st.ID)
		_, dirExists := os.Stat(dir)
		proxyLabel := embeddedProxyLabel(st.ProxyURL)
		if labeler != nil {
			proxyLabel = labeler(st.ProxyNodeID, st.ProxyURL)
		}
		device := DeterministicDeviceProfile(st.ID)
		status := StoreStatus{
			StoreID:        st.ID,
			ProfileID:      pid,
			ProfileName:    "Takealot - " + firstNonEmpty(st.Name, st.ID),
			LaunchCode:     code,
			Bound:          dirExists == nil || st.AntProfileID == pid,
			ProxyModeLabel: proxyLabel,
			DeviceSummary:  device.Summary(),
		}
		if inst, ok := runningCopy[st.ID]; ok {
			inst.mu.Lock()
			status.Running = inst.running
			status.DebugPort = inst.debugPort
			status.DebugReady = inst.running && inst.debugPort > 0
			status.Pid = inst.pid
			status.LastError = inst.lastError
			if inst.running {
				status.Bound = true
			}
			inst.mu.Unlock()
		}
		snap.Stores[st.ID] = status
	}
	return snap
}

func embeddedProxyLabel(proxyURL string) string {
	trimmed := strings.TrimSpace(proxyURL)
	if trimmed == "" || strings.EqualFold(trimmed, DirectProxyURL) || trimmed == DirectProxyID {
		return "直连"
	}
	return "独立代理"
}

func (e *embeddedRuntime) startOrReuse(
	ctx context.Context,
	chromePath string,
	store StoreRef,
	startURLs []string,
	forceRestart bool,
	openTabsIfRunning bool,
	saveBinding BindCallback,
) (*LaunchResult, error) {
	if e.testStart != nil {
		return e.testStart(ctx, chromePath, store, startURLs, forceRestart, openTabsIfRunning, saveBinding)
	}
	if strings.TrimSpace(chromePath) == "" {
		return nil, errors.New("尚未安装内置指纹浏览器内核，请在管理中心或「全局设置」点击一键下载 Fingerprint Chromium 内核")
	}

	profileID := EmbeddedProfileID(store.ID)
	launchCode := EmbeddedLaunchCode(store.ID)
	profileName := "Takealot - " + firstNonEmpty(store.Name, store.ID)
	profileDir := e.profileDir(store.ID)
	_, existedErr := os.Stat(profileDir)
	created := os.IsNotExist(existedErr)

	wantProxy := strings.TrimSpace(store.ProxyURL)
	wantNodeID := strings.TrimSpace(store.ProxyNodeID)
	existing := e.get(store.ID)
	if existing != nil {
		existing.mu.Lock()
		isRunning := existing.running
		port := existing.debugPort
		oldProxy := existing.proxyURL
		oldNodeID := existing.proxyNodeID
		existing.mu.Unlock()

		if isRunning && !forceRestart && oldProxy == wantProxy && oldNodeID == wantNodeID && port > 0 {
			cdpBase := fmt.Sprintf("http://127.0.0.1:%d", port)
			if _, err := getCDPBrowserWS(ctx, cdpBase); err == nil {
				if openTabsIfRunning && len(startURLs) > 0 {
					openURLsInRunningBrowser(ctx, cdpBase, startURLs)
				}
				if saveBinding != nil && (store.AntProfileID != profileID || store.AntLaunchCode != launchCode) {
					_ = saveBinding(store.ID, profileID, launchCode)
				}
				return &LaunchResult{
					StoreID:     store.ID,
					ProfileID:   profileID,
					ProfileName: profileName,
					LaunchCode:  launchCode,
					Created:     false,
					Running:     true,
					DebugPort:   port,
					DebugReady:  true,
					CDPURL:      cdpBase,
					StartURLs:   startURLs,
				}, nil
			}
		}
		if isRunning {
			_ = e.stop(store.ID)
		}
	}

	if err := os.MkdirAll(profileDir, 0700); err != nil {
		return nil, fmt.Errorf("创建店铺浏览器目录失败: %w", err)
	}

	debugPort, err := allocateLoopbackPort()
	if err != nil {
		return nil, fmt.Errorf("分配调试端口失败: %w", err)
	}

	proxyArg, bridge, err := resolveChromiumProxy(wantProxy)
	if err != nil {
		return nil, err
	}

	seed := DeterministicFingerprintSeed(store.ID)
	device := DeterministicDeviceProfile(store.ID)
	args := buildEmbeddedChromiumArgs(profileDir, debugPort, seed, device, proxyArg, startURLs)

	cmd := exec.Command(chromePath, args...)
	cmd.Dir = filepath.Dir(chromePath)
	var stderrBuf limitedBuffer
	cmd.Stderr = &stderrBuf

	if err := cmd.Start(); err != nil {
		if bridge != nil {
			_ = bridge.Close()
		}
		return nil, fmt.Errorf("启动指纹浏览器内核失败: %w", err)
	}

	inst := &embeddedInstance{
		storeID:     store.ID,
		profileID:   profileID,
		profileName: profileName,
		launchCode:  launchCode,
		seed:        seed,
		userDataDir: profileDir,
		proxyURL:    wantProxy,
		proxyNodeID: wantNodeID,
		cmd:         cmd,
		pid:         cmd.Process.Pid,
		debugPort:   debugPort,
		bridge:      bridge,
		exited:      make(chan struct{}),
		running:     true,
	}

	e.mu.Lock()
	e.instances[store.ID] = inst
	e.mu.Unlock()

	go func() {
		waitErr := cmd.Wait()
		inst.mu.Lock()
		inst.running = false
		inst.debugPort = 0
		if waitErr != nil && inst.lastError == "" {
			inst.lastError = waitErr.Error()
		}
		if inst.bridge != nil {
			_ = inst.bridge.Close()
			inst.bridge = nil
		}
		inst.mu.Unlock()
		close(inst.exited)
	}()

	cdpBase := fmt.Sprintf("http://127.0.0.1:%d", debugPort)
	if err := waitCDPReady(ctx, cdpBase, inst.exited); err != nil {
		_ = e.stop(store.ID)
		detail := strings.TrimSpace(stderrBuf.String())
		if detail != "" {
			return nil, fmt.Errorf("指纹浏览器启动未就绪: %v (%s)", err, detail)
		}
		return nil, fmt.Errorf("指纹浏览器启动未就绪: %w", err)
	}

	if saveBinding != nil && (store.AntProfileID != profileID || store.AntLaunchCode != launchCode) {
		_ = saveBinding(store.ID, profileID, launchCode)
	}

	return &LaunchResult{
		StoreID:     store.ID,
		ProfileID:   profileID,
		ProfileName: profileName,
		LaunchCode:  launchCode,
		Created:     created,
		Running:     true,
		DebugPort:   debugPort,
		DebugReady:  true,
		CDPURL:      cdpBase,
		StartURLs:   startURLs,
	}, nil
}

func (e *embeddedRuntime) stop(storeID string) error {
	inst := e.get(storeID)
	if inst == nil {
		return nil
	}
	inst.mu.Lock()
	cmd := inst.cmd
	running := inst.running
	inst.running = false
	inst.debugPort = 0
	exited := inst.exited
	bridge := inst.bridge
	inst.bridge = nil
	inst.mu.Unlock()

	if bridge != nil {
		_ = bridge.Close()
	}
	if !running || cmd == nil || cmd.Process == nil {
		return nil
	}

	if runtime.GOOS == "windows" {
		_ = cmd.Process.Kill()
	} else {
		_ = cmd.Process.Signal(syscall.SIGTERM)
	}
	select {
	case <-exited:
	case <-time.After(3 * time.Second):
		_ = cmd.Process.Kill()
		select {
		case <-exited:
		case <-time.After(2 * time.Second):
		}
	}
	return nil
}

func (e *embeddedRuntime) CloseAll() {
	e.mu.Lock()
	ids := make([]string, 0, len(e.instances))
	for id := range e.instances {
		ids = append(ids, id)
	}
	e.mu.Unlock()
	for _, id := range ids {
		_ = e.stop(id)
	}
}

func buildEmbeddedChromiumArgs(profileDir string, debugPort int, seed uint32, device DeviceProfile, proxyServer string, startURLs []string) []string {
	platform := "windows"
	switch runtime.GOOS {
	case "darwin":
		platform = "macos"
	case "linux":
		platform = "linux"
	}
	if device.WindowWidth <= 0 || device.WindowHeight <= 0 {
		device.WindowWidth, device.WindowHeight = 1440, 900
	}
	if device.CPUCores <= 0 {
		device.CPUCores = 8
	}
	args := []string{
		"--user-data-dir=" + profileDir,
		"--remote-debugging-port=" + strconv.Itoa(debugPort),
		"--remote-debugging-address=127.0.0.1",
		"--fingerprint=" + strconv.FormatUint(uint64(seed), 10),
		"--fingerprint-brand=Chrome",
		"--fingerprint-platform=" + platform,
		"--fingerprint-hardware-concurrency=" + strconv.Itoa(device.CPUCores),
		fmt.Sprintf("--window-size=%d,%d", device.WindowWidth, device.WindowHeight),
		"--timezone=Africa/Johannesburg",
		"--lang=en-ZA",
		"--accept-lang=en-ZA,en-US,en",
		"--disable-non-proxied-udp",
		"--fingerprinting-canvas-image-data-noise",
		"--fingerprinting-client-rects-noise",
		"--disable-sync",
		"--no-first-run",
		"--no-default-browser-check",
		"--disable-background-networking",
		"--disable-features=Translate",
	}
	if strings.TrimSpace(proxyServer) != "" {
		args = append(args,
			"--proxy-server="+strings.TrimSpace(proxyServer),
			"--proxy-bypass-list=127.0.0.1;localhost;[::1]",
			"--host-resolver-rules="+buildHostResolverRules(proxyServer),
		)
	}
	for _, u := range startURLs {
		if trimmed := strings.TrimSpace(u); trimmed != "" {
			args = append(args, trimmed)
		}
	}
	return args
}

// buildHostResolverRules prevents Chromium from performing local OS DNS lookups
// for remote targets when a proxy is configured, while still permitting local
// loopback access (for the local workspace UI and sing-box) and resolving the
// proxy server's own hostname if a domain-based manual proxy is used.
func buildHostResolverRules(proxyServer string) string {
	rules := []string{
		"MAP * ~NOTFOUND",
		"EXCLUDE 127.0.0.1",
		"EXCLUDE localhost",
		"EXCLUDE ::1",
	}
	if u, err := url.Parse(strings.TrimSpace(proxyServer)); err == nil {
		host := strings.TrimSpace(u.Hostname())
		if host != "" && host != "127.0.0.1" && !strings.EqualFold(host, "localhost") && host != "::1" {
			rules = append(rules, "EXCLUDE "+host)
		}
	}
	return strings.Join(rules, " , ")
}

func allocateLoopbackPort() (int, error) {
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		return 0, err
	}
	defer ln.Close()
	return ln.Addr().(*net.TCPAddr).Port, nil
}

func waitCDPReady(ctx context.Context, cdpBase string, exited <-chan struct{}) error {
	deadline := time.Now().Add(30 * time.Second)
	for {
		select {
		case <-ctx.Done():
			return ctx.Err()
		case <-exited:
			return errors.New("浏览器进程已提前退出")
		default:
		}
		probeCtx, cancel := context.WithTimeout(ctx, 2*time.Second)
		_, err := getCDPBrowserWS(probeCtx, cdpBase)
		cancel()
		if err == nil {
			return nil
		}
		if time.Now().After(deadline) {
			return errors.New("等待调试端口就绪超时")
		}
		select {
		case <-ctx.Done():
			return ctx.Err()
		case <-exited:
			return errors.New("浏览器进程已提前退出")
		case <-time.After(150 * time.Millisecond):
		}
	}
}

func openURLsInRunningBrowser(ctx context.Context, cdpBase string, urls []string) {
	tabCtx, cancel := context.WithTimeout(ctx, 8*time.Second)
	defer cancel()
	browserWS, err := getCDPBrowserWS(tabCtx, cdpBase)
	if err != nil {
		return
	}
	bconn, err := dialCDP(tabCtx, browserWS)
	if err != nil {
		return
	}
	defer bconn.Close()

	var lastTargetID string
	for _, raw := range urls {
		trimmed := strings.TrimSpace(raw)
		if trimmed == "" {
			continue
		}
		var res struct {
			TargetID string `json:"targetId"`
		}
		if err := bconn.Call(tabCtx, "Target.createTarget", map[string]any{"url": trimmed}, &res); err == nil && res.TargetID != "" {
			lastTargetID = res.TargetID
		}
	}
	if lastTargetID != "" {
		_ = bconn.Call(tabCtx, "Target.activateTarget", map[string]any{"targetId": lastTargetID}, nil)
	}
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
