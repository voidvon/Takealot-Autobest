package antbrowser

import (
	"archive/zip"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"slices"
	"strconv"
	"strings"
	"sync"
	"time"

	"takealot/pkg/localstate"
)

const (
	fingerprintChromiumRepo   = "adryfish/fingerprint-chromium"
	defaultGitHubProxyPrefix  = "https://gh-proxy.com/"
	fallbackMacOSReleaseTag   = "148.0.7778.215"
	fallbackMacOSAssetURL     = "https://github.com/adryfish/fingerprint-chromium/releases/download/148.0.7778.215/ungoogled-chromium_148.0.7778.215-1.1_macos.dmg"
	fallbackWindowsReleaseTag = "158.0.8127.107"
	fallbackWindowsAssetURL   = "https://github.com/adryfish/fingerprint-chromium/releases/download/158.0.8127.107/ungoogled-chromium_158.0.8127.107-1.1_windows_x64.zip"
	fallbackLinuxReleaseTag   = "158.0.8127.107"
	fallbackLinuxAssetURL     = "https://github.com/adryfish/fingerprint-chromium/releases/download/158.0.8127.107/ungoogled-chromium-158.0.8127.107-1-x86_64_linux.tar.xz"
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

type kernelManager struct {
	mu       sync.RWMutex
	dataRoot string
	progress KernelStatus
	busy     bool
}

func newKernelManager(dataRoot string) *kernelManager {
	return &kernelManager{
		dataRoot: dataRoot,
		progress: KernelStatus{
			Platform: runtime.GOOS + "/" + runtime.GOARCH,
			Status:   "idle",
		},
	}
}

func (k *kernelManager) chromeDir() string {
	if k.dataRoot == "" {
		return ""
	}
	return filepath.Join(k.dataRoot, "chrome")
}

func (k *kernelManager) FindExecutable(customPath string) (string, string) {
	if path, ok := findChromiumBinary(customPath); ok {
		return path, detectKernelVersion(path)
	}
	var candidates []string
	if dir := k.chromeDir(); dir != "" {
		if path, ok := installedChromium(dir); ok {
			return path, detectKernelVersion(path)
		}
		candidates = append(candidates, dir)
	}
	if exe, err := os.Executable(); err == nil {
		exeDir := filepath.Dir(exe)
		candidates = append(candidates, filepath.Join(exeDir, "chrome"))
		// macOS .app bundle: Contents/MacOS -> Contents/Resources/chrome
		if runtime.GOOS == "darwin" {
			candidates = append(candidates, filepath.Join(exeDir, "..", "Resources", "chrome"))
		}
	}
	for _, root := range candidates {
		if path, ok := findChromiumBinary(root); ok {
			return path, detectKernelVersion(path)
		}
	}
	return "", ""
}

const kernelPrefix = "fingerprint-chromium-"

func installedChromium(dir string) (string, bool) {
	// Store only a directory name so that the data folder remains portable.
	raw, _ := os.ReadFile(filepath.Join(dir, ".current"))
	name := strings.TrimSpace(string(raw))
	if strings.HasPrefix(name, kernelPrefix) && filepath.Base(name) == name {
		if path, ok := findChromiumBinary(filepath.Join(dir, name)); ok {
			return path, true
		}
	}
	// Older installations have no marker. Compare dotted versions numerically.
	entries, _ := os.ReadDir(dir)
	var versions []string
	for _, entry := range entries {
		if entry.IsDir() && strings.HasPrefix(entry.Name(), kernelPrefix) {
			versions = append(versions, entry.Name())
		}
	}
	slices.SortFunc(versions, func(a, b string) int {
		parts := func(s string) []string { return strings.Split(strings.TrimPrefix(s, kernelPrefix), ".") }
		return slices.CompareFunc(parts(b), parts(a), func(x, y string) int {
			i, _ := strconv.Atoi(x)
			j, _ := strconv.Atoi(y)
			return i - j
		})
	})
	for _, version := range versions {
		if path, ok := findChromiumBinary(filepath.Join(dir, version)); ok {
			return path, true
		}
	}
	return "", false
}

func (k *kernelManager) Status(customPath string) KernelStatus {
	k.mu.RLock()
	st := k.progress
	busy := k.busy
	k.mu.RUnlock()

	st.Platform = runtime.GOOS + "/" + runtime.GOARCH
	if !busy {
		if path, ver := k.FindExecutable(customPath); path != "" {
			st.Installed = true
			st.ExecutablePath = path
			if ver != "" {
				st.Version = ver
			}
			if st.Status == "idle" || st.Status == "ready" {
				st.Status = "ready"
				st.Percent = 100
				st.Message = "内置指纹浏览器内核已就绪"
			}
		} else {
			st.Installed = false
			st.ExecutablePath = ""
			if st.Status == "ready" {
				st.Status = "idle"
				st.Percent = 0
			}
		}
	}
	return st
}

func (k *kernelManager) StartDownload(useProxy bool, customURL string) error {
	if k.dataRoot == "" {
		return errors.New("数据目录未初始化，无法下载内核")
	}
	k.mu.Lock()
	if k.busy {
		k.mu.Unlock()
		return errors.New("指纹浏览器内核正在下载中，请稍候")
	}
	k.busy = true
	k.progress = KernelStatus{
		Platform: runtime.GOOS + "/" + runtime.GOARCH,
		Status:   "checking",
		Message:  "正在获取最新 Fingerprint Chromium 内核版本...",
	}
	k.mu.Unlock()

	go k.runDownload(useProxy, strings.TrimSpace(customURL))
	return nil
}

func (k *kernelManager) setProgress(fn func(*KernelStatus)) {
	k.mu.Lock()
	defer k.mu.Unlock()
	fn(&k.progress)
}

func (k *kernelManager) fail(err error) {
	k.mu.Lock()
	defer k.mu.Unlock()
	k.busy = false
	k.progress.Status = "error"
	k.progress.Error = err.Error()
	k.progress.Message = "下载指纹浏览器内核失败"
}

func (k *kernelManager) runDownload(useProxy bool, customURL string) {
	defer func() {
		k.mu.Lock()
		k.busy = false
		k.mu.Unlock()
	}()

	tag, assetURL, assetName, err := resolveKernelDownloadAsset(customURL)
	if err != nil {
		k.fail(err)
		return
	}
	downloadURL := assetURL
	if useProxy && strings.HasPrefix(downloadURL, "https://github.com/") {
		downloadURL = defaultGitHubProxyPrefix + downloadURL
	}

	chromeDir := k.chromeDir()
	if err := os.MkdirAll(chromeDir, 0755); err != nil {
		k.fail(fmt.Errorf("创建内核目录失败: %w", err))
		return
	}

	tmpArchive := filepath.Join(chromeDir, ".download-"+assetName)
	_ = os.Remove(tmpArchive)
	defer os.Remove(tmpArchive)

	k.setProgress(func(s *KernelStatus) {
		s.Status = "downloading"
		s.Version = tag
		s.Message = fmt.Sprintf("正在下载 Fingerprint Chromium %s...", tag)
	})

	if err := k.downloadFile(downloadURL, tmpArchive); err != nil {
		k.fail(err)
		return
	}

	k.setProgress(func(s *KernelStatus) {
		s.Status = "extracting"
		s.Percent = 99
		s.Message = "下载完成，正在解压安装指纹浏览器内核..."
	})

	destDir := filepath.Join(chromeDir, kernelPrefix+sanitizeTag(tag))
	_ = os.RemoveAll(destDir)
	if err := os.MkdirAll(destDir, 0755); err != nil {
		k.fail(fmt.Errorf("创建安装目录失败: %w", err))
		return
	}

	if err := extractKernelArchive(tmpArchive, assetName, destDir); err != nil {
		_ = os.RemoveAll(destDir)
		k.fail(err)
		return
	}

	execPath, ok := findChromiumBinary(destDir)
	if !ok {
		_ = os.RemoveAll(destDir)
		k.fail(errors.New("解压完成但未找到浏览器可执行文件"))
		return
	}
	if err := localstate.WriteFile(filepath.Join(chromeDir, ".current"), []byte(filepath.Base(destDir)), 0600); err != nil {
		k.fail(fmt.Errorf("保存当前内核版本失败: %w", err))
		return
	}

	k.mu.Lock()
	k.busy = false
	k.progress = KernelStatus{
		Installed:      true,
		ExecutablePath: execPath,
		Version:        tag,
		Platform:       runtime.GOOS + "/" + runtime.GOARCH,
		Status:         "ready",
		Percent:        100,
		Message:        fmt.Sprintf("Fingerprint Chromium %s 安装完成，可立即启动店铺实例", tag),
	}
	k.mu.Unlock()
}

func (k *kernelManager) downloadFile(targetURL, destPath string) error {
	client := &http.Client{
		Timeout: 30 * time.Minute,
		Transport: &http.Transport{
			Proxy:                 http.ProxyFromEnvironment,
			ResponseHeaderTimeout: 30 * time.Second,
		},
	}
	req, err := http.NewRequestWithContext(context.Background(), http.MethodGet, targetURL, nil)
	if err != nil {
		return err
	}
	req.Header.Set("User-Agent", "Takealot-Autobest/1.0")
	resp, err := client.Do(req)
	if err != nil {
		return fmt.Errorf("下载请求失败（若国内网络受限请勾选 GitHub 加速代理）: %w", err)
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		return fmt.Errorf("下载服务器返回 HTTP %d", resp.StatusCode)
	}

	out, err := os.Create(destPath)
	if err != nil {
		return err
	}
	defer out.Close()

	total := resp.ContentLength
	var downloaded int64
	buf := make([]byte, 64*1024)
	lastTick := time.Now()
	var lastBytes int64

	for {
		n, readErr := resp.Body.Read(buf)
		if n > 0 {
			if _, wErr := out.Write(buf[:n]); wErr != nil {
				return wErr
			}
			downloaded += int64(n)
			now := time.Now()
			if elapsed := now.Sub(lastTick); elapsed >= 350*time.Millisecond {
				bps := float64(downloaded-lastBytes) / elapsed.Seconds()
				speedStr := formatBytesSpeed(bps)
				pct := 0
				if total > 0 {
					pct = int(downloaded * 98 / total)
					if pct > 98 {
						pct = 98
					}
				}
				k.setProgress(func(s *KernelStatus) {
					s.Downloaded = downloaded
					s.Total = total
					s.Percent = pct
					s.Speed = speedStr
				})
				lastTick = now
				lastBytes = downloaded
			}
		}
		if readErr == io.EOF {
			break
		}
		if readErr != nil {
			return fmt.Errorf("下载中断: %w", readErr)
		}
	}
	return out.Sync()
}

func resolveKernelDownloadAsset(customURL string) (tag, downloadURL, assetName string, err error) {
	if customURL != "" {
		return "custom", customURL, filepath.Base(strings.Split(customURL, "?")[0]), nil
	}
	client := &http.Client{
		Timeout: 10 * time.Second,
		Transport: &http.Transport{
			Proxy: http.ProxyFromEnvironment,
		},
	}
	req, err := http.NewRequest(http.MethodGet, "https://api.github.com/repos/"+fingerprintChromiumRepo+"/releases?per_page=10", nil)
	if err == nil {
		req.Header.Set("User-Agent", "Takealot-Autobest/1.0")
		if resp, doErr := client.Do(req); doErr == nil {
			defer resp.Body.Close()
			if resp.StatusCode == http.StatusOK {
				var releases []struct {
					TagName string `json:"tag_name"`
					Assets  []struct {
						Name               string `json:"name"`
						BrowserDownloadURL string `json:"browser_download_url"`
					} `json:"assets"`
				}
				if json.NewDecoder(io.LimitReader(resp.Body, 2*1024*1024)).Decode(&releases) == nil {
					for _, rel := range releases {
						for _, asset := range rel.Assets {
							if matchesCurrentOSAsset(asset.Name) {
								return rel.TagName, asset.BrowserDownloadURL, asset.Name, nil
							}
						}
					}
				}
			}
		}
	}
	// Fallback to verified official release assets if GitHub API is rate-limited.
	switch runtime.GOOS {
	case "darwin":
		return fallbackMacOSReleaseTag, fallbackMacOSAssetURL, filepath.Base(fallbackMacOSAssetURL), nil
	case "windows":
		return fallbackWindowsReleaseTag, fallbackWindowsAssetURL, filepath.Base(fallbackWindowsAssetURL), nil
	case "linux":
		return fallbackLinuxReleaseTag, fallbackLinuxAssetURL, filepath.Base(fallbackLinuxAssetURL), nil
	default:
		return "", "", "", fmt.Errorf("暂不支持当前平台自动下载指纹浏览器内核: %s/%s", runtime.GOOS, runtime.GOARCH)
	}
}

func matchesCurrentOSAsset(name string) bool {
	lower := strings.ToLower(name)
	switch runtime.GOOS {
	case "darwin":
		return strings.Contains(lower, "macos") && strings.HasSuffix(lower, ".dmg")
	case "windows":
		return strings.Contains(lower, "windows") && strings.HasSuffix(lower, ".zip")
	case "linux":
		return strings.Contains(lower, "linux") && strings.HasSuffix(lower, ".tar.xz")
	default:
		return false
	}
}

func extractKernelArchive(archivePath, assetName, destDir string) error {
	lower := strings.ToLower(assetName)
	switch {
	case strings.HasSuffix(lower, ".zip"):
		return extractZipArchive(archivePath, destDir)
	case strings.HasSuffix(lower, ".dmg") && runtime.GOOS == "darwin":
		return extractMacOSDMG(archivePath, destDir)
	case strings.HasSuffix(lower, ".tar.xz"):
		cmd := exec.Command("tar", "-xJf", archivePath, "-C", destDir)
		if out, err := cmd.CombinedOutput(); err != nil {
			return fmt.Errorf("解压 tar.xz 失败: %v (%s)", err, strings.TrimSpace(string(out)))
		}
		return nil
	default:
		return fmt.Errorf("不支持的内核安装包格式: %s", assetName)
	}
}

func extractMacOSDMG(dmgPath, destDir string) error {
	mountDir, err := os.MkdirTemp("", "takealot-fp-dmg-*")
	if err != nil {
		return err
	}
	defer os.RemoveAll(mountDir)

	attach := exec.Command("hdiutil", "attach", "-nobrowse", "-readonly", "-mountpoint", mountDir, dmgPath)
	if out, err := attach.CombinedOutput(); err != nil {
		return fmt.Errorf("挂载 macOS 镜像失败: %v (%s)", err, strings.TrimSpace(string(out)))
	}
	defer func() {
		_ = exec.Command("hdiutil", "detach", mountDir, "-force").Run()
	}()

	entries, err := os.ReadDir(mountDir)
	if err != nil {
		return err
	}
	var appSrc string
	for _, e := range entries {
		if e.IsDir() && strings.HasSuffix(strings.ToLower(e.Name()), ".app") {
			appSrc = filepath.Join(mountDir, e.Name())
			break
		}
	}
	if appSrc == "" {
		return errors.New("DMG 镜像中未找到 Chromium.app")
	}

	appDst := filepath.Join(destDir, filepath.Base(appSrc))
	cp := exec.Command("ditto", appSrc, appDst)
	if out, err := cp.CombinedOutput(); err != nil {
		return fmt.Errorf("复制 Chromium.app 失败: %v (%s)", err, strings.TrimSpace(string(out)))
	}
	_ = exec.Command("xattr", "-dr", "com.apple.quarantine", appDst).Run()
	return nil
}

func extractZipArchive(zipPath, destDir string) error {
	r, err := zip.OpenReader(zipPath)
	if err != nil {
		return fmt.Errorf("打开 ZIP 安装包失败: %w", err)
	}
	defer r.Close()

	cleanDest := filepath.Clean(destDir) + string(os.PathSeparator)
	for _, f := range r.File {
		targetPath := filepath.Join(destDir, f.Name)
		if !strings.HasPrefix(filepath.Clean(targetPath)+string(os.PathSeparator), cleanDest) && filepath.Clean(targetPath) != filepath.Clean(destDir) {
			return fmt.Errorf("压缩包包含非法路径: %s", f.Name)
		}
		if f.FileInfo().IsDir() {
			if err := os.MkdirAll(targetPath, 0755); err != nil {
				return err
			}
			continue
		}
		if err := os.MkdirAll(filepath.Dir(targetPath), 0755); err != nil {
			return err
		}
		src, err := f.Open()
		if err != nil {
			return err
		}
		mode := f.Mode()
		if mode == 0 {
			mode = 0644
		}
		dst, err := os.OpenFile(targetPath, os.O_CREATE|os.O_TRUNC|os.O_WRONLY, mode)
		if err != nil {
			_ = src.Close()
			return err
		}
		_, copyErr := io.Copy(dst, src)
		_ = dst.Close()
		_ = src.Close()
		if copyErr != nil {
			return copyErr
		}
	}
	return nil
}

func findChromiumBinary(base string) (string, bool) {
	base = strings.TrimSpace(base)
	if base == "" {
		return "", false
	}
	info, err := os.Stat(base)
	if err != nil {
		return "", false
	}
	if !info.IsDir() {
		return base, true
	}
	if strings.HasSuffix(strings.ToLower(base), ".app") && runtime.GOOS == "darwin" {
		macOSDir := filepath.Join(base, "Contents", "MacOS")
		for _, name := range []string{"Chromium", "Google Chrome", "chrome"} {
			p := filepath.Join(macOSDir, name)
			if st, err := os.Stat(p); err == nil && !st.IsDir() {
				return p, true
			}
		}
		// WalkDir visits its root first. Never recurse into the same bundle.
		return "", false
	}

	var candidates []string
	switch runtime.GOOS {
	case "darwin":
		candidates = []string{
			"Chromium.app/Contents/MacOS/Chromium",
			"Google Chrome.app/Contents/MacOS/Google Chrome",
			"chrome",
		}
	case "windows":
		candidates = []string{"chrome.exe"}
	default:
		candidates = []string{"chrome", "chromium", "chrome-bin"}
	}

	for _, rel := range candidates {
		p := filepath.Join(base, filepath.FromSlash(rel))
		if st, err := os.Stat(p); err == nil && !st.IsDir() {
			return p, true
		}
	}

	baseDepth := strings.Count(filepath.ToSlash(filepath.Clean(base)), "/")
	var matched string
	_ = filepath.WalkDir(base, func(path string, entry os.DirEntry, err error) error {
		if err != nil || matched != "" {
			return nil
		}
		if entry.IsDir() {
			depth := strings.Count(filepath.ToSlash(filepath.Clean(path)), "/") - baseDepth
			if depth > 5 {
				return filepath.SkipDir
			}
			if runtime.GOOS == "darwin" && strings.HasSuffix(strings.ToLower(entry.Name()), ".app") {
				if bin, ok := findChromiumBinary(path); ok {
					matched = bin
					return filepath.SkipAll
				}
				return filepath.SkipDir
			}
			return nil
		}
		lower := strings.ToLower(entry.Name())
		if runtime.GOOS == "windows" && lower == "chrome.exe" {
			matched = path
			return filepath.SkipAll
		}
		if runtime.GOOS != "windows" && (lower == "chrome" || lower == "chromium") {
			if st, statErr := entry.Info(); statErr == nil && st.Mode()&0111 != 0 {
				matched = path
				return filepath.SkipAll
			}
		}
		return nil
	})
	return matched, matched != ""
}

func detectKernelVersion(execPath string) string {
	slash := filepath.ToSlash(execPath)
	for _, part := range strings.Split(slash, "/") {
		if strings.HasPrefix(part, kernelPrefix) {
			return strings.TrimPrefix(part, kernelPrefix)
		}
	}
	return ""
}

func sanitizeTag(tag string) string {
	tag = strings.TrimSpace(tag)
	if tag == "" {
		return "latest"
	}
	replacer := strings.NewReplacer("/", "_", "\\", "_", " ", "_", ":", "_")
	return replacer.Replace(tag)
}

func formatBytesSpeed(bps float64) string {
	switch {
	case bps >= 1024*1024:
		return fmt.Sprintf("%.1f MB/s", bps/(1024*1024))
	case bps >= 1024:
		return fmt.Sprintf("%.0f KB/s", bps/1024)
	default:
		return fmt.Sprintf("%.0f B/s", bps)
	}
}
