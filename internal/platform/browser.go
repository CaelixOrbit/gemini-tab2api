package platform

import (
	"context"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"sync"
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

	kinds := []BrowserKind{BrowserEdge, BrowserChrome}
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

func LaunchBrowser(ctx context.Context, browser BrowserExecutable, profileDir, extensionDir, startURL string) (*ManagedBrowser, error) {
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
	}
	if browser.Kind == BrowserEdge {
		path, err := filepath.Abs(extensionDir)
		if err != nil {
			return nil, err
		}
		args = append(args, "--load-extension="+path)
	}
	args = append(args, startURL)
	b := &ManagedBrowser{
		Kind:       browser.Kind,
		Path:       browser.Path,
		ProfileDir: profileDir,
		done:       make(chan struct{}),
	}
	if err := b.start(args); err != nil {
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
