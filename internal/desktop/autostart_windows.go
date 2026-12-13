package desktop

import (
	"errors"
	"fmt"

	"golang.org/x/sys/windows"
	"golang.org/x/sys/windows/registry"
)

const loginRunKey = `Software\Microsoft\Windows\CurrentVersion\Run`

func autoStartEnabled(mode string) bool {
	key, err := registry.OpenKey(registry.CURRENT_USER, loginRunKey, registry.QUERY_VALUE)
	if err != nil {
		return false
	}
	defer key.Close()
	value, _, err := key.GetStringValue("GeminiTab2API-" + mode)
	return err == nil && value != ""
}

func setAutoStart(mode string, enabled bool) error {
	name := "GeminiTab2API-" + mode
	if enabled {
		args, err := loginCommand(mode)
		if err != nil {
			return err
		}
		cmd := windows.ComposeCommandLine(args)
		if len(windows.StringToUTF16(cmd)) > 261 {
			return errors.New("程序路径过长，请将程序移至较短的路径后再开启自启")
		}
		key, _, err := registry.CreateKey(registry.CURRENT_USER, loginRunKey, registry.SET_VALUE)
		if err != nil {
			return fmt.Errorf("无法打开登录启动项：%w", err)
		}
		defer key.Close()
		if err := key.SetStringValue(name, cmd); err != nil {
			return fmt.Errorf("无法保存登录启动项：%w", err)
		}
		return nil
	}
	key, err := registry.OpenKey(registry.CURRENT_USER, loginRunKey, registry.SET_VALUE)
	if errors.Is(err, registry.ErrNotExist) {
		return nil
	}
	if err != nil {
		return fmt.Errorf("无法打开登录启动项：%w", err)
	}
	defer key.Close()
	if err := key.DeleteValue(name); err != nil && !errors.Is(err, registry.ErrNotExist) {
		return fmt.Errorf("无法删除登录启动项：%w", err)
	}
	return nil
}
