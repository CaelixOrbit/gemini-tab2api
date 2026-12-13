//go:build !linux || !arm64

package browser

import (
	"archive/zip"
	"context"
	"fmt"
	"io"
	"net/http"
	"os"
	"path/filepath"
	"runtime"
	"strconv"
	"strings"
	"time"
)

const snapshotsURL = "https://storage.googleapis.com/chromium-browser-snapshots/"

type snapshot struct {
	bucket, folder, executable string
}

var snapshots = map[string]snapshot{
	"windows/amd64": {"Win_x64", "chrome-win", "chrome.exe"},
	"windows/arm64": {"Win_Arm64", "chrome-win", "chrome.exe"},
	"darwin/amd64":  {"Mac", "chrome-mac", "Chromium.app/Contents/MacOS/Chromium"},
	"darwin/arm64":  {"Mac_Arm", "chrome-mac", "Chromium.app/Contents/MacOS/Chromium"},
	"linux/amd64":   {"Linux_x64", "chrome-linux", "chrome"},
}

const target = runtime.GOOS + "/" + runtime.GOARCH

func isBrowserFile(path string) bool {
	info, err := os.Stat(path)
	return err == nil && info.Mode().IsRegular()
}

func ChromiumPath(dataDir string) (string, error) {
	s, ok := snapshots[target]
	if !ok {
		return "", fmt.Errorf("没有适用于 %s 的 Chromium 快照", target)
	}
	path := filepath.Join(dataDir, "browser", s.bucket, s.folder, s.executable)
	if _, err := os.Stat(path); os.IsNotExist(err) {
		return "", nil
	} else if err != nil {
		return "", err
	}
	return path, nil
}

// InstallChromium only publishes a fully extracted snapshot. Subsequent launches
// use the local copy without a network request.
func InstallChromium(ctx context.Context, dataDir string, progress func(int)) error {
	exe, err := ChromiumPath(dataDir)
	if err != nil {
		return err
	}
	if exe != "" {
		progress(100)
		return nil
	}
	dir := filepath.Join(dataDir, "browser")
	if err := os.MkdirAll(dir, 0700); err != nil {
		return err
	}
	tmp, err := os.MkdirTemp(dir, ".install-")
	if err != nil {
		return err
	}
	defer os.RemoveAll(tmp)

	s := snapshots[target]
	archive := filepath.Join(tmp, "snapshot.zip")
	if err := s.download(ctx, archive, progress); err != nil {
		return fmt.Errorf("下载 Chromium 失败: %w", err)
	}
	progress(90)
	payload := filepath.Join(tmp, "payload")
	if err := os.Mkdir(payload, 0700); err != nil {
		return err
	}
	if err := extractChromium(ctx, archive, payload, progress); err != nil {
		return fmt.Errorf("解压 Chromium 失败: %w", err)
	}
	if !isBrowserFile(filepath.Join(payload, s.folder, s.executable)) {
		return fmt.Errorf("Chromium 安装包缺少可执行文件")
	}
	if err := ctx.Err(); err != nil {
		return err
	}
	dest := filepath.Join(dir, s.bucket)
	if err := os.Rename(payload, dest); err != nil {
		return err
	}
	progress(100)
	return nil
}

func snapshotRequest(ctx context.Context, url string) (*http.Response, error) {
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, url, nil)
	if err != nil {
		return nil, err
	}
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		return nil, err
	}
	if resp.StatusCode != http.StatusOK {
		resp.Body.Close()
		return nil, fmt.Errorf("%s: %s", url, resp.Status)
	}
	return resp, nil
}

func (s snapshot) download(ctx context.Context, archive string, progress func(int)) error {
	ctx, cancel := context.WithTimeout(ctx, 30*time.Minute)
	defer cancel()
	base := snapshotsURL + s.bucket + "/"
	resp, err := snapshotRequest(ctx, base+"LAST_CHANGE")
	if err != nil {
		return err
	}
	data, err := io.ReadAll(io.LimitReader(resp.Body, 64))
	resp.Body.Close()
	if err != nil {
		return err
	}
	revision, err := strconv.ParseUint(strings.TrimSpace(string(data)), 10, 64)
	if err != nil {
		return err
	}
	resp, err = snapshotRequest(ctx, fmt.Sprintf("%s%d/%s.zip", base, revision, s.folder))
	if err != nil {
		return err
	}
	defer resp.Body.Close()
	f, err := os.Create(archive)
	if err != nil {
		return err
	}
	total := resp.ContentLength
	if total <= 0 {
		total, _ = strconv.ParseInt(resp.Header.Get("X-Goog-Stored-Content-Length"), 10, 64)
	}
	var downloaded int64
	for {
		n, err := io.CopyN(f, resp.Body, 1<<20)
		downloaded += n
		if err == io.EOF {
			return f.Close()
		}
		if err != nil {
			f.Close()
			return err
		}
		if total > 0 {
			progress(min(89, int(downloaded*90/total)))
		}
	}
}

func extractChromium(ctx context.Context, archive, tmp string, progress func(int)) error {
	files, err := zip.OpenReader(archive)
	if err != nil {
		return err
	}
	defer files.Close()
	root, err := os.OpenRoot(tmp)
	if err != nil {
		return err
	}
	defer root.Close()
	last := 90
	for i, file := range files.File {
		if err := ctx.Err(); err != nil {
			return err
		}
		if err := extractEntry(root, file); err != nil {
			return err
		}
		if p := 90 + i*10/len(files.File); p > last {
			progress(p)
			last = p
		}
	}
	return nil
}

func extractEntry(root *os.Root, file *zip.File) error {
	name, err := filepath.Localize(strings.TrimSuffix(file.Name, "/"))
	if err != nil {
		return err
	}
	if file.FileInfo().IsDir() {
		return root.MkdirAll(name, 0700)
	}
	if err := root.MkdirAll(filepath.Dir(name), 0700); err != nil {
		return err
	}
	src, err := file.Open()
	if err != nil {
		return err
	}
	defer src.Close()
	// Chromium.app uses relative framework links.
	if file.Mode()&os.ModeSymlink != 0 {
		raw, err := io.ReadAll(src)
		if err != nil {
			return err
		}
		link := string(raw)
		if runtime.GOOS != "darwin" || filepath.IsAbs(link) || !filepath.IsLocal(filepath.Join(filepath.Dir(name), link)) {
			return fmt.Errorf("invalid Chromium link %q", name)
		}
		return root.Symlink(link, name)
	}
	dest, err := root.OpenFile(name, os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0600|file.Mode().Perm()&0100)
	if err != nil {
		return err
	}
	_, err = io.Copy(dest, src)
	closeErr := dest.Close()
	if err != nil {
		return err
	}
	return closeErr
}
