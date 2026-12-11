package desktop

import (
	"errors"
	"sync"

	"github.com/CaelixOrbit/gemini-tab2api/internal/gateway"
	"github.com/CaelixOrbit/gemini-tab2api/internal/platform"
)

// Status is the state the desktop window can display. The API key stays in Go.
type Status struct {
	State                 string `json:"state"`
	Mode                  string `json:"mode"`
	Version               string `json:"version"`
	Address               string `json:"address"`
	Browser               string `json:"browser"`
	BrowserPreference     string `json:"browserPreference"`
	BrowserVisible        bool   `json:"browserVisible"`
	BrowserAvailable      bool   `json:"browserAvailable"`
	BrowserWindowControls bool   `json:"browserWindowControls"`
	CloseToTray           bool   `json:"closeToTray"`
	ExtensionPath         string `json:"extensionPath"`
	Error                 string `json:"error"`
}

// Session shares the running gateway with the desktop controls.
type Session struct {
	mu               sync.Mutex
	status           Status
	server           *gateway.Server
	browser          *platform.ManagedBrowser
	apiKey           string
	visibilityChosen bool
}

func NewSession(mode, version string, browserWindowControls, closeToTray bool) *Session {
	return &Session{status: Status{
		State:                 "starting",
		Mode:                  mode,
		Version:               version,
		BrowserPreference:     "auto",
		BrowserWindowControls: browserWindowControls,
		CloseToTray:           closeToTray,
	}}
}

func (s *Session) BrowserConfigured(preference string) {
	if preference != string(platform.BrowserEdge) && preference != string(platform.BrowserChrome) {
		preference = "auto"
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	s.status.BrowserPreference = preference
}

func (s *Session) GatewayStarted(server *gateway.Server, address, apiKey, extensionPath string) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.server = server
	s.status.Address = address
	s.apiKey = apiKey
	s.status.ExtensionPath = extensionPath
}

func (s *Session) BrowserStarted(browser *platform.ManagedBrowser) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.browser = browser
	s.status.Browser = string(browser.Kind)
	s.status.BrowserVisible = s.status.BrowserWindowControls
	s.status.BrowserAvailable = true
}

func (s *Session) BrowserReady(hidden bool) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.browser == nil {
		return
	}
	s.browser.StartOffscreen()
	if hidden && !s.visibilityChosen && s.browser.HideMain() {
		s.status.BrowserVisible = false
	}
}

func (s *Session) Finish(err error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.server = nil
	s.browser = nil
	s.apiKey = ""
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
	quit     func()
}

func NewService(session *Session, copyText func(string) bool, quit func()) *Service {
	return &Service{session: session, copyText: copyText, quit: quit}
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
		status.State = "stopped"
		status.Address = ""
		status.BrowserAvailable = false
		status.BrowserVisible = false
		return status
	default:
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
	session.visibilityChosen = true
	session.status.BrowserVisible = visible
	return nil
}

func (s *Service) CopyAddress() error {
	return s.copy(s.Status().Address)
}

func (s *Service) CopyAPIKey() error {
	s.session.mu.Lock()
	apiKey := s.session.apiKey
	s.session.mu.Unlock()
	return s.copy(apiKey)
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
