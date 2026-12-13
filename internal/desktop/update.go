package desktop

import (
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"regexp"
	"strings"
	"time"

	"github.com/wailsapp/wails/v3/pkg/application"
)

const (
	releaseAPI  = "https://api.github.com/repos/CaelixOrbit/gemini-tab2api/releases/latest"
	releasePage = "https://github.com/CaelixOrbit/gemini-tab2api/releases/latest"
)

type UpdateInfo struct {
	Version   string `json:"version"`
	Available bool   `json:"available"`
	Notes     string `json:"notes"`
	URL       string `json:"url"`
}

// Only stable releases may be offered. At equal major/minor/patch, a stable
// version is newer than every prerelease; build metadata has no precedence.
var releaseVersion = regexp.MustCompile(`^v?(0|[1-9][0-9]*)\.(0|[1-9][0-9]*)\.(0|[1-9][0-9]*)(-[0-9A-Za-z-]+(?:\.[0-9A-Za-z-]+)*)?(?:\+[0-9A-Za-z-]+(?:\.[0-9A-Za-z-]+)*)?$`)

func newerRelease(latest []string, current string) bool {
	local := releaseVersion.FindStringSubmatch(current)
	if local == nil {
		return false
	}
	for i := 1; i <= 3; i++ {
		if len(latest[i]) != len(local[i]) {
			return len(latest[i]) > len(local[i])
		}
		if latest[i] != local[i] {
			return latest[i] > local[i]
		}
	}
	return local[4] != ""
}

func (s *Service) CheckUpdate() (UpdateInfo, error) {
	client := http.Client{Timeout: 10 * time.Second}
	req, err := http.NewRequest(http.MethodGet, releaseAPI, nil)
	if err != nil {
		return UpdateInfo{}, err
	}
	req.Header.Set("Accept", "application/vnd.github+json")
	req.Header.Set("User-Agent", "Gemini-Tab2API")
	resp, err := client.Do(req)
	if err != nil {
		return UpdateInfo{}, errors.New("无法连接 GitHub，请检查网络后重试")
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		return UpdateInfo{}, fmt.Errorf("检查更新失败，GitHub 返回 HTTP %d", resp.StatusCode)
	}
	var release struct {
		Tag        string `json:"tag_name"`
		Body       string `json:"body"`
		Draft      bool   `json:"draft"`
		Prerelease bool   `json:"prerelease"`
	}
	if err := json.NewDecoder(io.LimitReader(resp.Body, 2<<20)).Decode(&release); err != nil {
		return UpdateInfo{}, errors.New("无法读取 GitHub 版本信息")
	}
	latest := releaseVersion.FindStringSubmatch(release.Tag)
	if release.Draft || release.Prerelease || !strings.HasPrefix(release.Tag, "v") || latest == nil || latest[4] != "" {
		return UpdateInfo{}, errors.New("未找到有效的正式版本")
	}
	s.session.mu.Lock()
	current := s.session.status.Version
	s.session.mu.Unlock()
	u := &s.session.updates
	u.mu.Lock()
	defer u.mu.Unlock()
	available := u.ctx != nil && u.ctx.Err() == nil && newerRelease(latest, current)
	u.offer = ""
	if available {
		u.offer = release.Tag
	}
	return UpdateInfo{
		Version:   release.Tag,
		Available: available,
		Notes:     release.Body,
		URL:       releasePage,
	}, nil
}

func (s *Service) OpenRelease() error {
	return application.Get().Browser.OpenURL(releasePage)
}
