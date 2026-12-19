package xray

import (
	"archive/zip"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"sync"
	"time"
)

// coreMu serialises core downloads: the client runs up to four task workers
// concurrently (cmd/client/main.go), so two xray tasks can race to fetch the
// core; later callers re-check the filesystem under the lock and no-op.
var coreMu sync.Mutex

const (
	releasesAPI    = "https://api.github.com/repos/XTLS/Xray-core/releases/latest"
	apiTimeout     = 30 * time.Second
	maxAPIBody     = 4 << 20  // the release JSON lists ~70 assets, stays well below this
	maxArchiveBody = 256 << 20 // release zips are ~10-25 MiB; generous ceiling
	maxCoreBody    = 128 << 20 // the xray binary itself
	githubUA       = "check-host-node (+https://github.com/Sep121/check-host)"
)

// ConfigDir returns the node config directory, mirroring cmd/client
// configPath(): CH_CONFIG_DIR wins, else the OS user-config dir. Duplicated
// on purpose — configPath is unexported and internal packages cannot import
// cmd/. The Xray-core artifacts live in its "xray" subdirectory (CoreDir).
func ConfigDir() string {
	if custom := os.Getenv("CH_CONFIG_DIR"); custom != "" {
		return custom
	}
	base, err := os.UserConfigDir()
	if err != nil {
		base = "."
	}
	return filepath.Join(base, "check-host-node")
}

// CoreDir is the directory the downloaded Xray-core binary lives in.
func CoreDir() string {
	return filepath.Join(ConfigDir(), "xray")
}

// FindCore locates a usable Xray-core binary, in order:
//
//  1. explicit (-xray-path flag / CH_XRAY_PATH env);
//  2. next to this client's own executable — on Android os.Executable() is
//     libclient.so inside nativeLibraryDir (see NodeService.kt launching
//     File(applicationInfo.nativeLibraryDir, "libclient.so")), so a packaged
//     libxray.so sitting beside it is found here;
//  3. CoreDir (a previous EnsureCore download);
//  4. EnsureCore: download from the latest XTLS/Xray-core GitHub release.
//
// ctx bounds the lookup/download, so a task timeout also aborts a slow
// download.
func FindCore(ctx context.Context, explicit string) (string, error) {
	if explicit != "" {
		if info, err := os.Stat(explicit); err != nil {
			return "", fmt.Errorf("xray binary not found at %q (-xray-path / CH_XRAY_PATH): %v", explicit, err)
		} else if info.IsDir() {
			return "", fmt.Errorf("-xray-path %q is a directory, not the xray binary", explicit)
		}
		return explicit, nil
	}

	if exe, err := os.Executable(); err == nil {
		dir := filepath.Dir(exe)
		for _, name := range []string{"xray", "xray.exe", "libxray.so"} {
			if p := filepath.Join(dir, name); fileExists(p) {
				return p, nil
			}
		}
	}

	dir := CoreDir()
	for _, name := range coreBinaryNames() {
		if p := filepath.Join(dir, name); fileExists(p) {
			return p, nil
		}
	}

	return EnsureCore(ctx)
}

// EnsureCore downloads the Xray-core release asset for GOOS/GOARCH and
// extracts the core binary into CoreDir. Callers serialise on coreMu and
// re-check for an existing binary, so concurrent workers don't race.
func EnsureCore(ctx context.Context) (string, error) {
	coreMu.Lock()
	defer coreMu.Unlock()

	dir := CoreDir()
	for _, name := range coreBinaryNames() {
		if p := filepath.Join(dir, name); fileExists(p) {
			return p, nil
		}
	}

	if mirror := strings.TrimRight(os.Getenv("CH_XRAY_MIRROR"), "/"); mirror != "" {
		// A mirror serves the release assets verbatim (e.g. a local cache of
		// github.com/XTLS/Xray-core/releases/download/<tag>/). Asset names are
		// deterministic per platform, so the releases API — rate-limited and
		// often unreachable exactly where mirrors are needed — is skipped.
		var lastErr error
		downloaded := false
		for _, name := range assetNames() {
			if err := downloadCore(ctx, mirror+"/"+name, dir); err != nil {
				lastErr = err
				continue
			}
			downloaded = true
			break
		}
		if !downloaded {
			return "", fmt.Errorf("downloading Xray-core from mirror %s failed: %v — install it manually and point -xray-path / CH_XRAY_PATH at the binary", mirror, lastErr)
		}
	} else {
		asset, err := latestCoreAsset(ctx)
		if err != nil {
			return "", fmt.Errorf("locating Xray-core release failed: %v — install it manually and point -xray-path / CH_XRAY_PATH at the binary", err)
		}
		if err := downloadCore(ctx, asset, dir); err != nil {
			return "", fmt.Errorf("downloading Xray-core failed: %v — install it manually and point -xray-path / CH_XRAY_PATH at the binary", err)
		}
	}
	for _, name := range coreBinaryNames() {
		if p := filepath.Join(dir, name); fileExists(p) {
			return p, nil
		}
	}
	return "", fmt.Errorf("downloaded archive contained no xray binary")
}

func coreBinaryNames() []string {
	if runtime.GOOS == "windows" {
		return []string{"xray.exe"}
	}
	return []string{"xray"}
}

func fileExists(p string) bool {
	info, err := os.Stat(p)
	return err == nil && !info.IsDir()
}

// assetNames lists the release asset file names to try for this platform,
// newest naming first; the second (old) amd64 pattern is the fallback.
// Verified against the XTLS/Xray-core v26.11.9 release. Android entries fall
// back to their linux counterparts.
func assetNames() []string {
	goos, goarch := runtime.GOOS, runtime.GOARCH
	switch {
	case goos == "windows" && goarch == "amd64":
		return []string{"Xray-windows-amd64.zip", "Xray-windows-64.zip"}
	case goos == "windows" && goarch == "arm64":
		return []string{"Xray-windows-arm64-v8a.zip"}
	case goos == "windows" && goarch == "386":
		return []string{"Xray-windows-32.zip"}
	case goos == "linux" && goarch == "amd64":
		return []string{"Xray-linux-amd64.zip", "Xray-linux-64.zip"}
	case goos == "linux" && goarch == "arm64":
		return []string{"Xray-linux-arm64-v8a.zip"}
	case goos == "linux" && goarch == "386":
		return []string{"Xray-linux-32.zip"}
	case goos == "linux" && goarch == "arm":
		return []string{"Xray-linux-arm32-v7a.zip"}
	case goos == "android" && goarch == "arm64":
		return []string{"Xray-android-arm64-v8a.zip", "Xray-linux-arm64-v8a.zip"}
	case goos == "android" && goarch == "amd64":
		return []string{"Xray-android-amd64.zip", "Xray-linux-amd64.zip"}
	case goos == "darwin" && goarch == "arm64":
		return []string{"Xray-macos-arm64-v8a.zip"}
	case goos == "darwin" && goarch == "amd64":
		return []string{"Xray-macos-64.zip"}
	default:
		return nil
	}
}

type githubRelease struct {
	TagName string `json:"tag_name"`
	Assets  []struct {
		Name               string `json:"name"`
		BrowserDownloadURL string `json:"browser_download_url"`
	} `json:"assets"`
}

// latestCoreAsset picks the matching asset's browser_download_url from the
// latest release. The GitHub API requires both Accept and User-Agent headers.
func latestCoreAsset(ctx context.Context) (string, error) {
	names := assetNames()
	if len(names) == 0 {
		return "", fmt.Errorf("no prebuilt Xray-core asset exists for %s/%s", runtime.GOOS, runtime.GOARCH)
	}

	ctx, cancel := context.WithTimeout(ctx, apiTimeout)
	defer cancel()
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, releasesAPI, nil)
	if err != nil {
		return "", err
	}
	req.Header.Set("Accept", "application/vnd.github+json")
	req.Header.Set("User-Agent", githubUA)

	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		return "", err
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		return "", fmt.Errorf("github api returned %s", resp.Status)
	}
	var rel githubRelease
	if err := json.NewDecoder(io.LimitReader(resp.Body, maxAPIBody)).Decode(&rel); err != nil {
		return "", err
	}
	for _, want := range names {
		for _, a := range rel.Assets {
			if strings.HasSuffix(strings.ToLower(a.Name), ".dgst") {
				continue // checksum sidecars, not archives
			}
			if strings.EqualFold(a.Name, want) && a.BrowserDownloadURL != "" {
				return a.BrowserDownloadURL, nil
			}
		}
	}
	return "", fmt.Errorf("release %s has no asset for %s/%s (tried %v)", rel.TagName, runtime.GOOS, runtime.GOARCH, names)
}

// downloadCore fetches the release zip to a temp file and extracts the core
// binary into dir.
func downloadCore(ctx context.Context, url, dir string) error {
	if err := os.MkdirAll(dir, 0o700); err != nil {
		return err
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, url, nil)
	if err != nil {
		return err
	}
	req.Header.Set("User-Agent", githubUA)
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		return err
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		return fmt.Errorf("download of %s returned %s", url, resp.Status)
	}

	tmp, err := os.CreateTemp("", "check-host-xray-*.zip")
	if err != nil {
		return err
	}
	tmpPath := tmp.Name()
	defer os.Remove(tmpPath)

	if _, err := io.Copy(tmp, io.LimitReader(resp.Body, maxArchiveBody)); err != nil {
		tmp.Close()
		return err
	}
	if err := tmp.Close(); err != nil {
		return err
	}
	return extractCore(tmpPath, dir)
}

// extractCore writes the zip entry whose basename is the xray binary into
// dir; everything else (geoip.dat, *.dgst, licenses) is skipped. Zip-slip
// guard: only the cleaned basename is used, and entries carrying ".." are
// rejected outright.
func extractCore(zipPath, dir string) error {
	r, err := zip.OpenReader(zipPath)
	if err != nil {
		return err
	}
	defer r.Close()

	for _, f := range r.File {
		if strings.HasSuffix(f.Name, "/") {
			continue // directory entry
		}
		if !isCoreBinaryName(filepath.Base(f.Name)) {
			continue
		}
		if strings.Contains(f.Name, "..") {
			return fmt.Errorf("refusing unsafe zip entry %q", f.Name)
		}
		dstPath := filepath.Join(dir, filepath.Base(f.Name))
		if err := copyZipEntry(f, dstPath); err != nil {
			return err
		}
		return nil
	}
	return fmt.Errorf("archive %s contains no xray binary", filepath.Base(zipPath))
}

func copyZipEntry(f *zip.File, dstPath string) error {
	src, err := f.Open()
	if err != nil {
		return err
	}
	defer src.Close()
	dst, err := os.OpenFile(dstPath, os.O_WRONLY|os.O_CREATE|os.O_TRUNC, 0o755)
	if err != nil {
		return err
	}
	_, err = io.Copy(dst, io.LimitReader(src, maxCoreBody))
	if cerr := dst.Close(); err == nil {
		err = cerr
	}
	if err != nil {
		return err
	}
	if runtime.GOOS != "windows" { // chmod is meaningful on linux/android/macos
		if err := os.Chmod(dstPath, 0o755); err != nil {
			return err
		}
	}
	return nil
}

func isCoreBinaryName(name string) bool {
	switch strings.ToLower(name) {
	case "xray", "xray.exe":
		return true
	}
	return false
}
