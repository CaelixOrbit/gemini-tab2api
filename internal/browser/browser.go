package browser

import (
	"context"
	"fmt"
	"os"
	"runtime"
	"sync"
	"time"
)

const GeminiAppURL = "https://gemini.google.com/app"

const gracefulExitTimeout = 3 * time.Second
const ChromiumSystem = runtime.GOOS == "linux" && runtime.GOARCH == "arm64"

type ManagedBrowser struct {
	Path       string
	ProfileDir string
	PID        int

	done      chan struct{}
	kill      func() error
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
		"--disable-background-mode",
		"--disable-backgrounding-occluded-windows",
		"--disable-renderer-backgrounding",
		"--disable-background-timer-throttling",
		"--disable-sync",
		"--hide-crash-restore-bubble",
		"--disable-extensions-except=" + extensionDir,
		"--load-extension=" + extensionDir,
	}
	if runtime.GOOS == "windows" {
		// Off-screen worker windows still need to render Gemini.
		args = append(args, "--disable-features=CalculateNativeWinOcclusion")
	}
	args = append(args, startURL)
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
		select {
		case <-b.done:
			return
		default:
		}
		b.requestClose()
		select {
		case <-b.done:
			return
		case <-time.After(gracefulExitTimeout):
			b.closeErr = b.kill()
		}
		if b.closeErr == nil {
			<-b.done
		}
	})
	return b.closeErr
}
