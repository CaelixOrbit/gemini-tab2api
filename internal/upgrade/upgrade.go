// Package upgrade installs a verified release next to the running program.
package upgrade

import (
	"debug/buildinfo"
	"errors"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
)

const binaryName = "gemini-tab2api"

// The caller serializes installation, restart and discard.
type Plan struct {
	exe, target, dir, staged, backup string
	original, replacement            os.FileInfo
	installed                        bool
}

// Prepare consumes a verified download without retaining the source file.
func Prepare(archive string) (*Plan, error) {
	exe, err := os.Executable()
	if err != nil {
		return nil, err
	}
	exe, err = filepath.EvalSymlinks(exe)
	if err != nil {
		return nil, err
	}
	for _, part := range strings.Split(filepath.ToSlash(filepath.Dir(exe)), "/") {
		if strings.HasPrefix(part, "go-build") || part == "AppTranslocation" {
			return nil, errors.New("请从固定安装位置运行后再更新")
		}
	}
	target := exe
	name := binaryName
	if runtime.GOOS == "windows" {
		name += ".exe"
	}
	if runtime.GOOS == "darwin" {
		target = filepath.Dir(filepath.Dir(filepath.Dir(exe)))
		if !strings.HasSuffix(target, ".app") || exe != filepath.Join(target, "Contents", "MacOS", binaryName) {
			return nil, errors.New("请从已安装的 .app 启动后再更新")
		}
		name = "Gemini Tab2API.app"
	}
	current, err := os.Lstat(target)
	if err != nil {
		return nil, err
	}
	dir, err := os.MkdirTemp(filepath.Dir(target), ".gt2a-update-")
	if err != nil {
		return nil, fmt.Errorf("无法在程序目录暂存更新，请确认目录可写：%w", err)
	}
	p := &Plan{exe: exe, target: target, dir: dir, staged: filepath.Join(dir, name), original: current}
	if err := p.unpack(archive); err != nil {
		p.Discard()
		return nil, fmt.Errorf("无法解包更新：%w", err)
	}
	candidate := p.staged
	if runtime.GOOS == "darwin" {
		candidate = filepath.Join(candidate, "Contents", "MacOS", binaryName)
	}
	if !validProgram(candidate) {
		p.Discard()
		return nil, errors.New("更新包中的程序与当前应用或系统架构不匹配")
	}
	p.replacement, err = os.Lstat(p.staged)
	if err != nil {
		p.Discard()
		return nil, err
	}
	return p, nil
}

func validProgram(path string) bool {
	info, err := buildinfo.ReadFile(path)
	if err != nil || info.Path != "github.com/CaelixOrbit/gemini-tab2api" {
		return false
	}
	var platform, arch string
	for _, setting := range info.Settings {
		switch setting.Key {
		case "GOOS":
			platform = setting.Value
		case "GOARCH":
			arch = setting.Value
		}
	}
	return platform == runtime.GOOS && arch == runtime.GOARCH
}

func copyProgram(path string, src io.Reader) error {
	dst, err := os.OpenFile(path, os.O_CREATE|os.O_EXCL|os.O_WRONLY, 0755)
	if err != nil {
		return err
	}
	_, err = io.Copy(dst, src)
	if err == nil {
		err = dst.Sync()
	}
	return errors.Join(err, dst.Close())
}

func unchanged(path string, expected os.FileInfo) bool {
	info, err := os.Lstat(path)
	return err == nil && os.SameFile(info, expected) && info.Size() == expected.Size() && info.ModTime().Equal(expected.ModTime())
}

func (p *Plan) Install() error {
	if p.installed || p.dir == "" || !unchanged(p.target, p.original) || !unchanged(p.staged, p.replacement) {
		return errors.New("当前程序或暂存文件已更改，请重新检查更新")
	}
	if err := p.replace(); err != nil {
		return fmt.Errorf("无法替换程序：%w", err)
	}
	p.installed = true
	return nil
}

// Restart runs after the old gateway has stopped and released the instance lock.
func (p *Plan) Restart() error {
	if !p.installed || p.dir == "" || !unchanged(p.target, p.replacement) {
		return errors.New("更新尚未安装或程序已更改")
	}
	cmd := exec.Command(p.exe, os.Args[1:]...)
	p.prepareCleanup(cmd)
	if err := cmd.Start(); err != nil {
		if restoreErr := p.rollback(); restoreErr != nil {
			return fmt.Errorf("启动新版失败（%v），恢复失败，旧版本保留在 %s：%w", err, p.dir, restoreErr)
		}
		p.installed = false
		p.Discard()
		return fmt.Errorf("启动新版失败，已恢复旧版本：%w", err)
	}
	_ = cmd.Process.Release()
	if runtime.GOOS != "windows" && unchanged(p.staged, p.original) {
		_ = os.RemoveAll(p.dir)
	}
	p.dir = ""
	return nil
}

// Discard only removes a private, uninstalled staging directory.
func (p *Plan) Discard() {
	if p != nil && !p.installed && p.dir != "" {
		_ = os.RemoveAll(p.dir)
		p.dir = ""
	}
}
