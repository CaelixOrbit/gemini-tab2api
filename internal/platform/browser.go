package platform

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"net/url"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/coder/websocket"
	"github.com/coder/websocket/wsjson"
)

const GeminiAppURL = "https://gemini.google.com/app"

type BrowserKind string

const (
	BrowserChrome BrowserKind = "chrome"
	BrowserEdge   BrowserKind = "edge"
)

type BrowserExecutable struct {
	Kind BrowserKind
	Path string
}

func DetectBrowser(preference, customPath string) (BrowserExecutable, error) {
	if customPath != "" {
		path, err := filepath.Abs(customPath)
		if err != nil {
			return BrowserExecutable{}, err
		}
		if !isBrowserFile(path) {
			return BrowserExecutable{}, fmt.Errorf("browser executable not found: %s", path)
		}
		name := strings.ToLower(filepath.Base(path))
		kind := BrowserChrome
		switch {
		case strings.Contains(name, "msedge"), strings.HasPrefix(name, "microsoft-edge"):
			kind = BrowserEdge
		case strings.Contains(name, "chrome"):
		case preference == string(BrowserEdge):
			kind = BrowserEdge
		}
		return BrowserExecutable{Kind: kind, Path: path}, nil
	}

	kinds := []BrowserKind{BrowserChrome, BrowserEdge}
	switch preference {
	case "", "auto":
	case string(BrowserChrome), string(BrowserEdge):
		kinds = []BrowserKind{BrowserKind(preference)}
	default:
		return BrowserExecutable{}, fmt.Errorf("unsupported browser preference %q", preference)
	}
	for _, kind := range kinds {
		if path := findBrowser(kind); path != "" {
			return BrowserExecutable{Kind: kind, Path: path}, nil
		}
	}
	return BrowserExecutable{}, fmt.Errorf("browser not found for preference %q", preference)
}

func isBrowserFile(path string) bool {
	info, err := os.Stat(path)
	return err == nil && info.Mode().IsRegular()
}

type ManagedBrowser struct {
	Kind       BrowserKind
	Path       string
	ProfileDir string
	PID        int

	done      chan struct{}
	stop      func() error
	closeOnce sync.Once
	closeErr  error
}

func browserArgs(profileDir string) []string {
	return []string{
		"--user-data-dir=" + profileDir,
		"--no-first-run",
		"--no-default-browser-check",
	}
}

func RegisterExtension(ctx context.Context, browser BrowserExecutable, profileDir, extensionDir, extensionID string) error {
	if err := os.MkdirAll(profileDir, 0700); err != nil {
		return err
	}
	extensionDir, err := filepath.Abs(extensionDir)
	if err != nil {
		return err
	}
	portFile := filepath.Join(profileDir, "DevToolsActivePort")
	if err := os.Remove(portFile); err != nil && !errors.Is(err, os.ErrNotExist) {
		return fmt.Errorf("remove stale DevToolsActivePort: %w", err)
	}
	ctx, cancel := context.WithTimeout(ctx, 20*time.Second)
	defer cancel()
	args := append(browserArgs(profileDir), "--remote-debugging-port=0", "--enable-unsafe-extension-debugging", "about:blank")
	cmd := exec.CommandContext(ctx, browser.Path, args...)
	if err := cmd.Start(); err != nil {
		return fmt.Errorf("start registration browser: %w", err)
	}
	defer func() {
		if cmd.ProcessState == nil {
			_ = cmd.Process.Kill()
			_ = cmd.Wait()
		}
	}()

	endpoint, err := waitForDevTools(ctx, portFile)
	if err != nil {
		return err
	}
	if err := loadUnpacked(ctx, endpoint, extensionDir, extensionID); err != nil {
		return err
	}
	time.Sleep(500 * time.Millisecond)
	if err := stopRegistrationBrowser(ctx, cmd.Process); err != nil {
		if killErr := cmd.Process.Kill(); killErr != nil && !errors.Is(killErr, os.ErrProcessDone) {
			return fmt.Errorf("stop registration browser: %w", errors.Join(err, killErr))
		}
	}
	if err := cmd.Wait(); err != nil && cmd.ProcessState == nil {
		return fmt.Errorf("wait for registration browser: %w", err)
	}
	return ctx.Err()
}

func waitForDevTools(ctx context.Context, portFile string) (string, error) {
	ticker := time.NewTicker(50 * time.Millisecond)
	defer ticker.Stop()
	for {
		data, err := os.ReadFile(portFile)
		if err == nil {
			portLine, path, ok := strings.Cut(strings.TrimSpace(string(data)), "\n")
			if ok && path != "" {
				port, err := strconv.ParseUint(strings.TrimSpace(portLine), 10, 16)
				if err != nil || port == 0 || !strings.HasPrefix(path, "/devtools/browser/") {
					return "", errors.New("invalid browser endpoint in DevToolsActivePort")
				}
				endpoint := url.URL{Scheme: "ws", Host: "127.0.0.1:" + strconv.FormatUint(port, 10), Path: path}
				return endpoint.String(), nil
			}
		} else if !errors.Is(err, os.ErrNotExist) {
			return "", fmt.Errorf("read DevToolsActivePort: %w", err)
		}
		select {
		case <-ctx.Done():
			return "", fmt.Errorf("wait for DevToolsActivePort: %w", ctx.Err())
		case <-ticker.C:
		}
	}
}

func loadUnpacked(ctx context.Context, endpoint, extensionDir, extensionID string) error {
	conn, _, err := websocket.Dial(ctx, endpoint, &websocket.DialOptions{
		HTTPClient: &http.Client{CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }},
	})
	if err != nil {
		return fmt.Errorf("open loopback DevTools WebSocket: %w", err)
	}
	defer conn.CloseNow()
	if err := wsjson.Write(ctx, conn, map[string]any{
		"id": 1, "method": "Extensions.loadUnpacked", "params": map[string]string{"path": extensionDir},
	}); err != nil {
		return fmt.Errorf("send Extensions.loadUnpacked: %w", err)
	}
	for {
		var reply struct {
			ID     int `json:"id"`
			Result struct {
				ID string `json:"id"`
			} `json:"result"`
			Error *struct {
				Code    int    `json:"code"`
				Message string `json:"message"`
			} `json:"error"`
		}
		if err := wsjson.Read(ctx, conn, &reply); err != nil {
			return fmt.Errorf("read Extensions.loadUnpacked reply: %w", err)
		}
		if reply.ID != 1 {
			continue
		}
		if reply.Error != nil {
			return fmt.Errorf("Extensions.loadUnpacked: DevTools error %d: %s", reply.Error.Code, reply.Error.Message)
		}
		if reply.Result.ID != extensionID {
			return fmt.Errorf("loaded extension ID %q, expected %q", reply.Result.ID, extensionID)
		}
		return nil
	}
}

func LaunchBrowser(ctx context.Context, browser BrowserExecutable, profileDir, startURL string) (*ManagedBrowser, error) {
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	if err := os.MkdirAll(profileDir, 0700); err != nil {
		return nil, err
	}
	if startURL == "" {
		startURL = GeminiAppURL
	}
	b := &ManagedBrowser{
		Kind:       browser.Kind,
		Path:       browser.Path,
		ProfileDir: profileDir,
		done:       make(chan struct{}),
	}
	if err := b.start(append(browserArgs(profileDir), startURL)); err != nil {
		return nil, fmt.Errorf("start %s: %w", b.Kind, err)
	}
	return b, nil
}

func (b *ManagedBrowser) Done() <-chan struct{} {
	return b.done
}

func (b *ManagedBrowser) Close() error {
	b.closeOnce.Do(func() {
		b.closeErr = b.stop()
		if b.closeErr == nil {
			<-b.done
		}
	})
	return b.closeErr
}
