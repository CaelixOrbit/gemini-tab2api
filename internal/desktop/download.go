package desktop

import (
	"bufio"
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"time"

	"github.com/CaelixOrbit/gemini-tab2api/internal/upgrade"
)

const releaseDownloads = "https://github.com/CaelixOrbit/gemini-tab2api/releases/download/"

func releaseAsset(ctx context.Context, tag, name string) (*http.Response, error) {
	path := releaseDownloads + url.PathEscape(tag) + "/" + url.PathEscape(name)
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, path, nil)
	if err != nil {
		return nil, err
	}
	req.Header.Set("User-Agent", "Gemini-Tab2API")
	client := http.Client{CheckRedirect: func(req *http.Request, via []*http.Request) error {
		host := req.URL.Hostname()
		if len(via) > 5 || req.URL.Scheme != "https" || (host != "github.com" && !strings.HasSuffix(host, ".githubusercontent.com")) {
			return errors.New("非预期的下载地址")
		}
		return nil
	}}
	resp, err := client.Do(req)
	if err != nil {
		return nil, fmt.Errorf("下载 %s 失败，请检查网络后重试", name)
	}
	if resp.StatusCode != http.StatusOK {
		resp.Body.Close()
		return nil, fmt.Errorf("下载 %s 失败，GitHub 返回 HTTP %d", name, resp.StatusCode)
	}
	return resp, nil
}

func checksum(ctx context.Context, tag, name string) ([]byte, error) {
	resp, err := releaseAsset(ctx, tag, "checksums.txt")
	if err != nil {
		return nil, err
	}
	defer resp.Body.Close()
	lines := bufio.NewScanner(io.LimitReader(resp.Body, 64<<10))
	for lines.Scan() {
		fields := strings.Fields(lines.Text())
		if len(fields) == 2 && strings.TrimPrefix(fields[1], "*") == name {
			if digest, err := hex.DecodeString(fields[0]); err == nil && len(digest) == sha256.Size {
				return digest, nil
			}
			break
		}
	}
	return nil, fmt.Errorf("发布清单中没有 %s 的有效 SHA-256 校验值", name)
}

func prepareUpdate(ctx context.Context, tag string, progress func(string, int)) (*upgrade.Plan, error) {
	ext := map[string]string{"windows": ".exe", "darwin": ".zip", "linux": ".tar.gz"}[runtime.GOOS]
	if ext == "" || (runtime.GOARCH != "amd64" && runtime.GOARCH != "arm64") {
		return nil, errors.New("当前平台暂无可用的应用内更新包")
	}
	name := fmt.Sprintf("gemini-tab2api-%s-%s-%s%s", runtime.GOOS, runtime.GOARCH, tag, ext)
	ctx, cancel := context.WithTimeout(ctx, 10*time.Minute)
	defer cancel()
	want, err := checksum(ctx, tag, name)
	if err != nil {
		return nil, err
	}
	dir, err := os.MkdirTemp("", "tab2api-update-")
	if err != nil {
		return nil, fmt.Errorf("无法创建更新目录：%w", err)
	}
	defer os.RemoveAll(dir)
	archive := filepath.Join(dir, name)
	got, err := downloadArchive(ctx, tag, archive, progress)
	if err != nil {
		return nil, err
	}
	progress("verifying", 100)
	if !bytes.Equal(want, got) {
		return nil, errors.New("更新包 SHA-256 校验失败，请重新下载")
	}
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	plan, err := upgrade.Prepare(archive)
	if err != nil {
		return nil, fmt.Errorf("准备更新失败：%w", err)
	}
	return plan, nil
}

func downloadArchive(ctx context.Context, tag, archive string, progress func(string, int)) ([]byte, error) {
	resp, err := releaseAsset(ctx, tag, filepath.Base(archive))
	if err != nil {
		return nil, err
	}
	defer resp.Body.Close()
	f, err := os.OpenFile(archive, os.O_CREATE|os.O_EXCL|os.O_WRONLY, 0600)
	if err != nil {
		return nil, fmt.Errorf("无法创建更新文件：%w", err)
	}
	hash := sha256.New()
	dst := io.MultiWriter(f, hash)
	var written int64
	for {
		n, err := io.CopyN(dst, resp.Body, 256<<10)
		written += n
		if err == io.EOF {
			break
		}
		if err != nil {
			f.Close()
			return nil, errors.New("更新包下载中断，请检查网络和可用磁盘空间后重试")
		}
		if resp.ContentLength > 0 {
			progress("downloading", min(99, int(100*written/resp.ContentLength)))
		}
	}
	if err := f.Close(); err != nil {
		return nil, fmt.Errorf("无法保存更新文件：%w", err)
	}
	return hash.Sum(nil), nil
}
