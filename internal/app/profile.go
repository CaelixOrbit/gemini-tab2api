package app

import (
	"context"
	"errors"
	"fmt"
	"os"
	"path/filepath"

	"github.com/CaelixOrbit/gemini-tab2api/internal/browser"
	"github.com/CaelixOrbit/gemini-tab2api/internal/env"
)

func clearStoppedProfile(ctx context.Context, managed *browser.ManagedBrowser, e env.Env) error {
	select {
	case <-managed.Done():
	default:
		return errors.New("Chromium 尚未退出，未清除登录数据")
	}

	// Reconstruct the application's one allowed profile from the environment.
	// Neither the GUI nor a configuration file can supply a deletion target.
	expected, err := env.Resolve(e.Mode == env.ModeDev)
	if err != nil {
		return err
	}
	if browser.ChromiumSystem && managed.Path == "/snap/bin/chromium" {
		if err := expected.UseSnapDirs(); err != nil {
			return err
		}
	}
	unsafe := errors.New("浏览器数据目录异常或包含链接，已取消清理")
	if expected.Mode != e.Mode || expected.ProfileDir != e.ProfileDir || managed.ProfileDir != e.ProfileDir ||
		!filepath.IsAbs(e.ProfileDir) || filepath.Base(e.ProfileDir) != "profile" {
		return unsafe
	}

	parent := filepath.Dir(e.ProfileDir)
	resolved, err := filepath.EvalSymlinks(e.ProfileDir)
	if err != nil || resolved != e.ProfileDir {
		return unsafe
	}
	before, err := os.Lstat(e.ProfileDir)
	if err != nil || !before.IsDir() || before.Mode()&os.ModeSymlink != 0 {
		return unsafe
	}
	root, err := os.OpenRoot(parent)
	if err != nil {
		return err
	}
	defer root.Close()
	info, err := root.Lstat("profile")
	if err != nil || !os.SameFile(before, info) {
		return unsafe
	}
	if ctx.Err() != nil {
		return errors.New("应用正在退出，已取消清理")
	}
	if err := root.RemoveAll("profile"); err != nil {
		return fmt.Errorf("清除浏览器登录数据失败：%w", err)
	}
	return nil
}
