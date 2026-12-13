//go:build darwin || linux

package desktop

import (
	"errors"
	"fmt"
	"html"
	"os"
	"path/filepath"
	"runtime"
	"strings"
)

func loginPath(mode string) (string, error) {
	if runtime.GOOS == "darwin" {
		home, err := os.UserHomeDir()
		if err != nil {
			return "", err
		}
		return filepath.Join(home, "Library", "LaunchAgents", "com.caelix.geminitab2api."+mode+".plist"), nil
	}
	root, err := os.UserConfigDir()
	if err != nil {
		return "", err
	}
	return filepath.Join(root, "autostart", "gemini-tab2api-"+mode+".desktop"), nil
}

func autoStartEnabled(mode string) bool {
	path, err := loginPath(mode)
	if err != nil {
		return false
	}
	info, err := os.Stat(path)
	return err == nil && info.Mode().IsRegular()
}

func loginFile(mode string, args []string) string {
	if runtime.GOOS == "darwin" {
		var argv strings.Builder
		for _, arg := range args {
			fmt.Fprintf(&argv, "<string>%s</string>", html.EscapeString(arg))
		}
		return fmt.Sprintf(`<?xml version="1.0" encoding="UTF-8"?>
<plist version="1.0"><dict>
<key>Label</key><string>com.caelix.geminitab2api.%s</string>
<key>ProgramArguments</key><array>%s</array>
<key>RunAtLoad</key><true/>
</dict></plist>
`, mode, argv.String())
	}
	// Escape Exec quoting first, then the desktop entry string itself.
	quote := strings.NewReplacer("\\", "\\\\", "\"", "\\\"", "$", "\\$", "`", "\\`", "%", "%%")
	exe := strings.ReplaceAll(quote.Replace(args[0]), "\\", "\\\\")
	command := "\"" + exe + "\""
	if len(args) > 1 {
		command += " " + args[1]
	}
	return "[Desktop Entry]\nType=Application\nName=Gemini Tab2API\nTerminal=false\nExec=" + command + "\n"
}

func setAutoStart(mode string, enabled bool) error {
	path, err := loginPath(mode)
	if err != nil {
		return fmt.Errorf("无法定位登录启动项目录：%w", err)
	}
	if !enabled {
		if err := os.Remove(path); err != nil && !errors.Is(err, os.ErrNotExist) {
			return fmt.Errorf("无法移除登录启动项：%w", err)
		}
		return nil
	}
	args, err := loginCommand(mode)
	if err != nil {
		return err
	}
	dir := filepath.Dir(path)
	if err := os.MkdirAll(dir, 0700); err != nil {
		return fmt.Errorf("无法创建登录启动项目录：%w", err)
	}
	f, err := os.CreateTemp(dir, ".tab2api-*")
	if err != nil {
		return fmt.Errorf("无法创建登录启动项：%w", err)
	}
	defer os.Remove(f.Name())
	_, err = f.WriteString(loginFile(mode, args))
	if closeErr := f.Close(); err == nil {
		err = closeErr
	}
	if err == nil {
		err = os.Rename(f.Name(), path)
	}
	if err != nil {
		return fmt.Errorf("无法保存登录启动项：%w", err)
	}
	return nil
}
