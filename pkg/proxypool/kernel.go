package proxypool

import (
	"archive/tar"
	"archive/zip"
	"compress/gzip"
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
	"strings"
	"sync"
	"time"
)

const (
	singBoxRepo               = "SagerNet/sing-box"
	defaultGitHubProxyPrefix  = "https://gh-proxy.com/"
	fallbackSingBoxVersion    = "1.11.4"
	fallbackSingBoxReleaseTag = "v1.11.4"
)

type kernelManager struct {
	mu       sync.RWMutex
	dataRoot string
	progress KernelStatus
	busy     bool

	versionCacheMu sync.Mutex
	versionCache   map[string]string
}

func newKernelManager(dataRoot string) *kernelManager {
	return &kernelManager{
		dataRoot: dataRoot,
		progress: KernelStatus{
			Platform: runtime.GOOS + "/" + runtime.GOARCH,
			Status:   "idle",
		},
		versionCache: make(map[string]string),
	}
}

func (k *kernelManager) singBoxDir() string {
	if k.dataRoot == "" {
		return ""
	}
	return filepath.Join(k.dataRoot, "singbox")
}

func (k *kernelManager) FindExecutable(customPath string) (string, string) {
	candidates := make([]string, 0, 6)
	if trimmed := strings.TrimSpace(customPath); trimmed != "" {
		candidates = append(candidates, trimmed)
	}
	if dir := k.singBoxDir(); dir != "" {
		candidates = append(candidates, dir)
	}
	if exe, err := os.Executable(); err == nil {
		exeDir := filepath.Dir(exe)
		candidates = append(candidates, filepath.Join(exeDir, "singbox"))
		if runtime.GOOS == "darwin" {
			candidates = append(candidates, filepath.Join(exeDir, "..", "Resources", "singbox"))
		}
	}
	for _, root := range candidates {
		if path, ok := findSingBoxBinary(root); ok {
			return path, k.detectVersion(path)
		}
	}
	if path, err := exec.LookPath("sing-box"); err == nil && path != "" {
		return path, k.detectVersion(path)
	}
	return "", ""
}

func (k *kernelManager) detectVersion(execPath string) string {
	k.versionCacheMu.Lock()
	if ver, ok := k.versionCache[execPath]; ok {
		k.versionCacheMu.Unlock()
		return ver
	}
	k.versionCacheMu.Unlock()

	ctx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
	defer cancel()
	out, err := exec.CommandContext(ctx, execPath, "version").CombinedOutput()
	if err != nil {
		return ""
	}
	ver := parseSingBoxVersionOutput(string(out))
	if ver != "" {
		k.versionCacheMu.Lock()
		k.versionCache[execPath] = ver
		k.versionCacheMu.Unlock()
	}
	return ver
}

func parseSingBoxVersionOutput(raw string) string {
	for _, line := range strings.Split(raw, "\n") {
		line = strings.TrimSpace(line)
		if strings.HasPrefix(strings.ToLower(line), "sing-box version ") {
			return strings.TrimSpace(line[len("sing-box version "):])
		}
	}
	return ""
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
				st.Message = "sing-box 内核已就绪"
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
		return errors.New("数据目录未初始化，无法下载 sing-box 内核")
	}
	k.mu.Lock()
	if k.busy {
		k.mu.Unlock()
		return errors.New("sing-box 内核正在下载中，请稍候")
	}
	k.busy = true
	k.progress = KernelStatus{
		Platform: runtime.GOOS + "/" + runtime.GOARCH,
		Status:   "checking",
		Message:  "正在获取最新 sing-box 内核版本...",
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
	k.progress.Message = "下载 sing-box 内核失败"
}

func (k *kernelManager) runDownload(useProxy bool, customURL string) {
	defer func() {
		k.mu.Lock()
		k.busy = false
		k.mu.Unlock()
	}()

	tag, assetURL, assetName, err := resolveSingBoxAsset(customURL)
	if err != nil {
		k.fail(err)
		return
	}
	downloadURL := assetURL
	if useProxy && strings.HasPrefix(downloadURL, "https://github.com/") {
		downloadURL = defaultGitHubProxyPrefix + downloadURL
	}

	baseDir := k.singBoxDir()
	if err := os.MkdirAll(baseDir, 0755); err != nil {
		k.fail(fmt.Errorf("创建 sing-box 目录失败: %w", err))
		return
	}

	tmpArchive := filepath.Join(baseDir, ".download-"+assetName)
	_ = os.Remove(tmpArchive)
	defer os.Remove(tmpArchive)

	k.setProgress(func(s *KernelStatus) {
		s.Status = "downloading"
		s.Version = strings.TrimPrefix(tag, "v")
		s.Message = fmt.Sprintf("正在下载 sing-box %s...", tag)
	})

	if err := k.downloadFile(downloadURL, tmpArchive); err != nil {
		k.fail(err)
		return
	}

	k.setProgress(func(s *KernelStatus) {
		s.Status = "extracting"
		s.Percent = 99
		s.Message = "下载完成，正在解压安装 sing-box..."
	})

	extractDir := filepath.Join(baseDir, "extract-tmp")
	_ = os.RemoveAll(extractDir)
	if err := os.MkdirAll(extractDir, 0755); err != nil {
		k.fail(fmt.Errorf("创建解压目录失败: %w", err))
		return
	}
	defer os.RemoveAll(extractDir)

	if err := extractSingBoxArchive(tmpArchive, assetName, extractDir); err != nil {
		k.fail(err)
		return
	}

	binSrc, ok := findSingBoxBinary(extractDir)
	if !ok {
		k.fail(errors.New("解压完成但未找到 sing-box 可执行文件"))
		return
	}

	binName := "sing-box"
	if runtime.GOOS == "windows" {
		binName = "sing-box.exe"
	}
	binDst := filepath.Join(baseDir, binName)
	if err := copyExecutable(binSrc, binDst); err != nil {
		k.fail(fmt.Errorf("安装 sing-box 可执行文件失败: %w", err))
		return
	}
	if runtime.GOOS == "darwin" {
		_ = exec.Command("xattr", "-d", "com.apple.quarantine", binDst).Run()
	}

	// Clear cached version for the updated binary path.
	k.versionCacheMu.Lock()
	delete(k.versionCache, binDst)
	k.versionCacheMu.Unlock()
	detectedVer := k.detectVersion(binDst)
	if detectedVer == "" {
		detectedVer = strings.TrimPrefix(tag, "v")
	}

	k.mu.Lock()
	k.busy = false
	k.progress = KernelStatus{
		Installed:      true,
		ExecutablePath: binDst,
		Version:        detectedVer,
		Platform:       runtime.GOOS + "/" + runtime.GOARCH,
		Status:         "ready",
		Percent:        100,
		Message:        fmt.Sprintf("sing-box %s 安装完成，可直接使用代理池节点", detectedVer),
	}
	k.mu.Unlock()
}

func (k *kernelManager) downloadFile(targetURL, destPath string) error {
	client := &http.Client{
		Timeout: 15 * time.Minute,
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
			if elapsed := now.Sub(lastTick); elapsed >= 250*time.Millisecond {
				bps := float64(downloaded-lastBytes) / elapsed.Seconds()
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
					s.Speed = formatBytesSpeed(bps)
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

func resolveSingBoxAsset(customURL string) (tag, downloadURL, assetName string, err error) {
	if customURL != "" {
		return "custom", customURL, filepath.Base(strings.Split(customURL, "?")[0]), nil
	}
	client := &http.Client{
		Timeout: 10 * time.Second,
		Transport: &http.Transport{
			Proxy: http.ProxyFromEnvironment,
		},
	}
	req, err := http.NewRequest(http.MethodGet, "https://api.github.com/repos/"+singBoxRepo+"/releases/latest", nil)
	if err == nil {
		req.Header.Set("User-Agent", "Takealot-Autobest/1.0")
		if resp, doErr := client.Do(req); doErr == nil {
			defer resp.Body.Close()
			if resp.StatusCode == http.StatusOK {
				var rel struct {
					TagName string `json:"tag_name"`
					Assets  []struct {
						Name               string `json:"name"`
						BrowserDownloadURL string `json:"browser_download_url"`
					} `json:"assets"`
				}
				if json.NewDecoder(io.LimitReader(resp.Body, 2*1024*1024)).Decode(&rel) == nil {
					for _, asset := range rel.Assets {
						if matchesSingBoxAsset(asset.Name, runtime.GOOS, runtime.GOARCH) {
							return rel.TagName, asset.BrowserDownloadURL, asset.Name, nil
						}
					}
				}
			}
		}
	}

	ext := ".tar.gz"
	if runtime.GOOS == "windows" {
		ext = ".zip"
	}
	goos := runtime.GOOS
	goarch := runtime.GOARCH
	if (goos != "darwin" && goos != "windows" && goos != "linux") || (goarch != "amd64" && goarch != "arm64") {
		return "", "", "", fmt.Errorf("暂不支持当前平台自动下载 sing-box: %s/%s", goos, goarch)
	}
	name := fmt.Sprintf("sing-box-%s-%s-%s%s", fallbackSingBoxVersion, goos, goarch, ext)
	url := fmt.Sprintf("https://github.com/%s/releases/download/%s/%s", singBoxRepo, fallbackSingBoxReleaseTag, name)
	return fallbackSingBoxReleaseTag, url, name, nil
}

func matchesSingBoxAsset(name, goos, goarch string) bool {
	lower := strings.ToLower(name)
	if strings.Contains(lower, "legacy") || strings.Contains(lower, "musl") || strings.Contains(lower, "fips") || strings.Contains(lower, "android") {
		return false
	}
	ext := ".tar.gz"
	if goos == "windows" {
		ext = ".zip"
	}
	suffix := fmt.Sprintf("-%s-%s%s", goos, goarch, ext)
	return strings.HasPrefix(lower, "sing-box-") && strings.HasSuffix(lower, suffix)
}

func extractSingBoxArchive(archivePath, assetName, destDir string) error {
	lower := strings.ToLower(assetName)
	switch {
	case strings.HasSuffix(lower, ".zip"):
		return extractZipArchive(archivePath, destDir)
	case strings.HasSuffix(lower, ".tar.gz") || strings.HasSuffix(lower, ".tgz"):
		return extractTarGzArchive(archivePath, destDir)
	default:
		return fmt.Errorf("不支持的 sing-box 安装包格式: %s", assetName)
	}
}

func extractTarGzArchive(archivePath, destDir string) error {
	f, err := os.Open(archivePath)
	if err != nil {
		return err
	}
	defer f.Close()
	gz, err := gzip.NewReader(f)
	if err != nil {
		return fmt.Errorf("打开 tar.gz 失败: %w", err)
	}
	defer gz.Close()

	tr := tar.NewReader(gz)
	cleanDest := filepath.Clean(destDir) + string(os.PathSeparator)
	for {
		hdr, err := tr.Next()
		if errors.Is(err, io.EOF) {
			break
		}
		if err != nil {
			return fmt.Errorf("读取 tar.gz 失败: %w", err)
		}
		targetPath := filepath.Join(destDir, hdr.Name)
		if !strings.HasPrefix(filepath.Clean(targetPath)+string(os.PathSeparator), cleanDest) && filepath.Clean(targetPath) != filepath.Clean(destDir) {
			return fmt.Errorf("压缩包包含非法路径: %s", hdr.Name)
		}
		switch hdr.Typeflag {
		case tar.TypeDir:
			if err := os.MkdirAll(targetPath, 0755); err != nil {
				return err
			}
		case tar.TypeReg:
			if err := os.MkdirAll(filepath.Dir(targetPath), 0755); err != nil {
				return err
			}
			mode := os.FileMode(hdr.Mode)
			if mode == 0 {
				mode = 0644
			}
			dst, err := os.OpenFile(targetPath, os.O_CREATE|os.O_TRUNC|os.O_WRONLY, mode)
			if err != nil {
				return err
			}
			_, copyErr := io.Copy(dst, io.LimitReader(tr, 256*1024*1024))
			_ = dst.Close()
			if copyErr != nil {
				return copyErr
			}
		}
	}
	return nil
}

func extractZipArchive(zipPath, destDir string) error {
	r, err := zip.OpenReader(zipPath)
	if err != nil {
		return fmt.Errorf("打开 ZIP 失败: %w", err)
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
		_, copyErr := io.Copy(dst, io.LimitReader(src, 256*1024*1024))
		_ = dst.Close()
		_ = src.Close()
		if copyErr != nil {
			return copyErr
		}
	}
	return nil
}

func findSingBoxBinary(base string) (string, bool) {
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

	wantName := "sing-box"
	if runtime.GOOS == "windows" {
		wantName = "sing-box.exe"
	}
	direct := filepath.Join(base, wantName)
	if st, err := os.Stat(direct); err == nil && !st.IsDir() {
		return direct, true
	}

	baseDepth := strings.Count(filepath.ToSlash(filepath.Clean(base)), "/")
	var matched string
	_ = filepath.WalkDir(base, func(path string, entry os.DirEntry, err error) error {
		if err != nil || matched != "" {
			return nil
		}
		if entry.IsDir() {
			depth := strings.Count(filepath.ToSlash(filepath.Clean(path)), "/") - baseDepth
			if depth > 4 {
				return filepath.SkipDir
			}
			return nil
		}
		if strings.EqualFold(entry.Name(), wantName) {
			matched = path
			return filepath.SkipAll
		}
		return nil
	})
	return matched, matched != ""
}

func copyExecutable(src, dst string) error {
	in, err := os.Open(src)
	if err != nil {
		return err
	}
	defer in.Close()

	tmp := dst + ".tmp"
	out, err := os.OpenFile(tmp, os.O_CREATE|os.O_TRUNC|os.O_WRONLY, 0755)
	if err != nil {
		return err
	}
	if _, err := io.Copy(out, in); err != nil {
		_ = out.Close()
		_ = os.Remove(tmp)
		return err
	}
	if err := out.Close(); err != nil {
		_ = os.Remove(tmp)
		return err
	}
	if err := os.Chmod(tmp, 0755); err != nil && runtime.GOOS != "windows" {
		_ = os.Remove(tmp)
		return err
	}
	return os.Rename(tmp, dst)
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
