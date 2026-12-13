package desktop

import (
	"errors"
	"strings"

	"github.com/CaelixOrbit/gemini-tab2api/internal/storage"
)

// Configure runs before the desktop window is created.
func (s *Session) Configure(path string, cfg storage.Config) {
	s.configPath, s.config = path, cfg
	s.status.SilentStart = s.status.TraySupported && cfg.SilentStart
	s.status.CloseToTray = s.status.TraySupported && cfg.CloseToTray
}

func (s *Service) SetAutoStart(enabled bool) error {
	session := s.session
	session.mu.Lock()
	defer session.mu.Unlock()
	if err := setAutoStart(session.status.Mode, enabled); err != nil {
		return err
	}
	session.status.AutoStart = enabled
	return nil
}

func (s *Service) SetSilentStart(enabled bool) error {
	return s.saveWindowSettings(func(c *storage.Config) { c.SilentStart = enabled })
}

func (s *Service) SetCloseToTray(enabled bool) error {
	return s.saveWindowSettings(func(c *storage.Config) { c.CloseToTray = enabled })
}

func (s *Service) saveWindowSettings(change func(*storage.Config)) error {
	session := s.session
	session.mu.Lock()
	defer session.mu.Unlock()
	if !session.status.TraySupported {
		return errors.New("当前平台不支持系统托盘")
	}
	cfg := session.config
	change(&cfg)
	if session.configPath == "" || cfg.APIKey == "" || cfg.Save(session.configPath) != nil {
		return errors.New("无法保存窗口设置")
	}
	session.config = cfg
	session.status.SilentStart = cfg.SilentStart
	session.status.CloseToTray = cfg.CloseToTray
	return nil
}

func (s *Service) GetAPIKey() string {
	s.session.mu.Lock()
	defer s.session.mu.Unlock()
	return s.session.config.APIKey
}

func (s *Service) GenerateAPIKey() (string, error) {
	return storage.GenerateAPIKey()
}

func (s *Service) SaveAPIKey(key string) error {
	key = strings.TrimSpace(key)
	if strings.IndexFunc(key, func(r rune) bool { return r < 33 || r > 126 }) >= 0 {
		return errors.New("API Key 只支持不含空格的可打印 ASCII 字符")
	}
	if key == "" {
		return errors.New("API Key 不能为空")
	}
	session := s.session
	session.mu.Lock()
	defer session.mu.Unlock()
	if session.server == nil {
		return errors.New("网关尚未启动")
	}
	cfg := session.config
	cfg.APIKey = key
	if cfg.Save(session.configPath) != nil {
		return errors.New("无法保存 API Key")
	}
	session.server.SetAPIKey(key)
	session.config = cfg
	return nil
}
