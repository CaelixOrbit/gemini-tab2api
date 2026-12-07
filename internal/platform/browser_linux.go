//go:build linux

package platform

func findBrowser(kind BrowserKind) string {
	if kind == BrowserEdge {
		return browserOnPath("microsoft-edge", "microsoft-edge-stable", "msedge")
	}
	return browserOnPath("google-chrome", "google-chrome-stable", "chromium", "chromium-browser", "chrome")
}
