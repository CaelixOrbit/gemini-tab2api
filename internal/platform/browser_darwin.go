//go:build darwin

package platform

import (
	"os"
	"path/filepath"
)

func findBrowser(kind BrowserKind) string {
	name := "Google Chrome"
	names := []string{"google-chrome", "google-chrome-stable", "chromium", "chrome"}
	if kind == BrowserEdge {
		name = "Microsoft Edge"
		names = []string{"microsoft-edge", "microsoft-edge-stable", "msedge"}
	}
	bundle := filepath.Join(name+".app", "Contents", "MacOS", name)
	if path := filepath.Join("/Applications", bundle); isBrowserFile(path) {
		return path
	}
	if home, err := os.UserHomeDir(); err == nil {
		if path := filepath.Join(home, "Applications", bundle); isBrowserFile(path) {
			return path
		}
	}
	return browserOnPath(names...)
}
