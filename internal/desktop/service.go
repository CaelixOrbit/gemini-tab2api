package desktop

import (
	"context"
	"errors"
	"sync"

	"github.com/CaelixOrbit/gemini-tab2api/internal/browser"
	"github.com/CaelixOrbit/gemini-tab2api/internal/gateway"
	"github.com/CaelixOrbit/gemini-tab2api/internal/logs"
	"github.com/CaelixOrbit/gemini-tab2api/internal/storage"
)

// Status is the state the desktop window can display. Key access is separate from polling.
type Status struct {
	State                 string `json:"state"`
	Mode                  string `json:"mode"`
	Version               string `json:"version"`
	Address               string `json:"address"`
	ChromiumSystem        bool   `json:"chromiumSystem"`
	ChromiumInstall       string `json:"chromiumInstall"`
	ChromiumProgress      int    `json:"chromiumProgress"`
	ChromiumError         string `json:"chromiumError"`
	BrowserVisible        bool   `json:"browserVisible"`
	BrowserAvailable      bool   `json:"browserAvailable"`
	BrowserWindowControls bool   `json:"browserWindowControls"`
	AutoStart             bool   `json:"autoStart"`
	CaptureFailures       bool   `json:"captureFailures"`
	SilentStart           bool   `json:"silentStart"`
	TraySupported         bool   `json:"traySupported"`
	CloseToTray           bool   `json:"closeToTray"`
	ExtensionPath         string `json:"extensionPath"`
	Error                 string `json:"error"`
}

// Session shares the running gateway with the desktop controls.
type Session struct {
	updates        updateManager
	mu             sync.Mutex
	status         Status
	server         *gateway.Server
	browser        *browser.ManagedBrowser
	config         storage.Config
	configPath     string
	profileClear   chan chan error
	hideWhenReady  bool
	installRequest chan struct{}
	journal        *logs.Store
}

func NewSession(mode, version string, browserWindowControls, traySupported bool) *Session {
	return &Session{profileClear: make(chan chan error), status: Status{
		State:                 "starting",
		Mode:                  mode,
		Version:               version,
		ChromiumSystem:        browser.ChromiumSystem,
		BrowserWindowControls: browserWindowControls,
		TraySupported:         traySupported,
		CloseToTray:           traySupported,
		AutoStart:             autoStartEnabled(mode),
	}}
}

func (s *Session) SetLogs(journal *logs.Store) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.journal = journal
}

// EnsureChromium pauses startup until the user requests installation.
func (s *Session) EnsureChromium(ctx context.Context, dataDir string) (string, error) {
	path, err := browser.ChromiumPath(dataDir)
	if err != nil || path != "" {
		return path, err
	}

	for {
		request := make(chan struct{})
		s.mu.Lock()
		s.installRequest = request
		s.status.ChromiumInstall = "required"
		if err != nil {
			s.status.ChromiumInstall = "failed"
			s.status.ChromiumError = err.Error()
		}
		s.mu.Unlock()
		select {
		case <-ctx.Done():
			return "", ctx.Err()
		case <-request:
		}

		s.journal.Record(logs.Info, "app.chromium_install_started", "开始安装 Chromium", nil)
		err = browser.InstallChromium(ctx, dataDir, func(percent int) {
			s.mu.Lock()
			s.status.ChromiumProgress = percent
			s.mu.Unlock()
		})
		if ctx.Err() != nil {
			s.journal.Record(logs.Warn, "app.chromium_install_cancelled", "已取消安装 Chromium", nil)
			return "", ctx.Err()
		}
		if err == nil {
			path, err = browser.ChromiumPath(dataDir)
			if err == nil && path == "" {
				err = errors.New("未找到 Chromium，请检查安装结果后重试")
			}
		}
		if err != nil {
			s.journal.Record(logs.Error, "app.chromium_install_failed", "Chromium 安装失败，请检查安装提示后重试", nil)
			continue
		}
		s.journal.Record(logs.Info, "app.chromium_install_completed", "Chromium 安装完成", nil)
		s.mu.Lock()
		s.status.ChromiumInstall = ""
		s.mu.Unlock()
		return path, nil
	}
}

func (s *Session) GatewayStarted(server *gateway.Server, address, extensionPath string, hideWhenReady bool) {
	s.mu.Lock()
	defer s.mu.Unlock()
	// The preference may have changed while waiting for Chromium installation.
	server.SetCaptureFailures(s.config.CaptureFailures)
	s.server = server
	s.status.Address = address
	s.status.ExtensionPath = extensionPath
	s.hideWhenReady = hideWhenReady
}

func (s *Session) BrowserStarted(managed *browser.ManagedBrowser) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.browser = managed
	s.status.State = "starting"
	s.status.Error = ""
	s.status.BrowserVisible = s.status.BrowserWindowControls
	s.status.BrowserAvailable = true
}

func (s *Session) BrowserRestarting(failure string) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.browser = nil
	s.status.BrowserAvailable = false
	s.status.BrowserVisible = false
	s.status.State = "browser_restarting"
	s.status.Error = failure
	if failure != "" {
		s.status.State = "browser_start_failed"
	}
}

func (s *Session) BrowserReady() bool {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.browser == nil {
		return false
	}
	s.browser.StartOffscreen()
	if s.hideWhenReady && s.status.BrowserVisible {
		if !s.browser.HideMain() {
			return false
		}
		s.status.BrowserVisible = false
	}
	return true
}

func (s *Session) Finish(err error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.installRequest = nil
	s.status.ChromiumInstall = ""
	s.server = nil
	s.browser = nil
	s.config.APIKey = ""
	s.status.Address = ""
	s.status.BrowserAvailable = false
	s.status.BrowserVisible = false
	s.status.State = "stopped"
	if err != nil {
		s.status.State = "error"
		s.status.Error = err.Error()
	}
}

// Service exposes only the desktop window's status and controls to Wails.
type Service struct {
	session  *Session
	copyText func(string) bool
	openDir  func(string) error
	quit     func()
}

func NewService(session *Session, copyText func(string) bool, openDir func(string) error, quit func()) *Service {
	return &Service{session: session, copyText: copyText, openDir: openDir, quit: quit}
}

func (s *Service) journal() *logs.Store {
	s.session.mu.Lock()
	defer s.session.mu.Unlock()
	return s.session.journal
}

func (s *Service) RecentLogs() []logs.Entry {
	journal := s.journal()
	if journal == nil {
		return []logs.Entry{}
	}
	return journal.Recent()
}

func (s *Service) OpenLogDir() error {
	journal := s.journal()
	if journal == nil || s.openDir(journal.Dir) != nil {
		return errors.New("无法打开应用日志目录")
	}
	return nil
}

func (s *Service) Status() Status {
	session := s.session
	session.mu.Lock()
	defer session.mu.Unlock()
	status := session.status
	if session.browser == nil {
		return status
	}

	select {
	case <-session.browser.Done():
		status.State = "browser_restarting"
		status.BrowserAvailable = false
		status.BrowserVisible = false
		return status
	default:
	}

	if session.browser.MainClosed() {
		status.BrowserVisible = false
	}
	connected, resumable, access := session.server.ExtensionStatus()
	switch {
	case !connected:
		status.State = "extension_disconnected"
	case !resumable:
		status.State = "extension_update_required"
	case access == "ready" || access == "login_required" || access == "restricted":
		status.State = access
	default:
		status.State = "waiting_for_gemini"
	}
	return status
}

func (s *Service) InstallChromium() {
	session := s.session
	session.mu.Lock()
	defer session.mu.Unlock()
	if session.installRequest == nil {
		return
	}
	session.status.ChromiumInstall = "installing"
	session.status.ChromiumProgress = 0
	session.status.ChromiumError = ""
	close(session.installRequest)
	session.installRequest = nil
}

func (s *Service) SetBrowserVisible(visible bool) error {
	session := s.session
	session.mu.Lock()
	defer session.mu.Unlock()
	if !session.status.BrowserWindowControls {
		return errors.New("请通过系统管理受管浏览器窗口")
	}
	if session.browser == nil {
		return errors.New("受管浏览器尚未启动")
	}

	var changed bool
	if visible {
		changed = session.browser.ShowMain()
	} else {
		changed = session.browser.HideMain()
	}
	if !changed {
		return errors.New("受管浏览器窗口当前不可用")
	}
	session.hideWhenReady = !visible
	session.status.BrowserVisible = visible
	return nil
}

func (s *Service) CopyAddress() error {
	return s.copy(s.Status().Address)
}

func (s *Service) CopyAPIKey() error {
	return s.copy(s.GetAPIKey())
}

func (s *Service) CopyExtensionPath() error {
	return s.copy(s.Status().ExtensionPath)
}

func (s *Service) copy(value string) error {
	if value == "" {
		return errors.New("当前内容尚未就绪")
	}
	if !s.copyText(value) {
		return errors.New("无法写入剪贴板")
	}
	return nil
}

func (s *Service) Quit() {
	s.quit()
}
