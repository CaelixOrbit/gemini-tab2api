package platform

import (
	"context"
	"fmt"
	"os"
	"runtime"
	"sync"
)

const GeminiAppURL = "https://gemini.google.com/app"

const BrowserChromium = "chromium"
const ChromiumSystem = runtime.GOOS == "linux" && runtime.GOARCH == "arm64"

func isBrowserFile(path string) bool {
	info, err := os.Stat(path)
	return err == nil && info.Mode().IsRegular()
}

type ManagedBrowser struct {
	Path       string
	ProfileDir string
	PID        int

	done      chan struct{}
	stop      func() error
	closeOnce sync.Once
	closeErr  error
	offscreen browserWindows
}

func LaunchBrowser(ctx context.Context, browser, profileDir, extensionDir, startURL string) (*ManagedBrowser, error) {
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	if err := os.MkdirAll(profileDir, 0700); err != nil {
		return nil, err
	}
	if startURL == "" {
		startURL = GeminiAppURL
	}
	args := []string{
		"--user-data-dir=" + profileDir,
		"--no-first-run",
		"--no-default-browser-check",
		"--disable-backgrounding-occluded-windows",
		"--disable-renderer-backgrounding",
		"--disable-background-timer-throttling",
		"--disable-sync",
		"--hide-crash-restore-bubble",
		"--disable-extensions-except=" + extensionDir,
		"--load-extension=" + extensionDir,
		startURL,
	}
	b := &ManagedBrowser{
		Path:       browser,
		ProfileDir: profileDir,
		done:       make(chan struct{}),
	}
	if err := b.start(args); err != nil {
		return nil, fmt.Errorf("start Chromium: %w", err)
	}
	return b, nil
}

func (b *ManagedBrowser) Done() <-chan struct{} {
	return b.done
}

func (b *ManagedBrowser) Close() error {
	b.closeOnce.Do(func() {
		b.stopOffscreen()
		b.closeErr = b.stop()
		if b.closeErr == nil {
			<-b.done
		}
	})
	return b.closeErr
}
