//go:build windows

package upgrade

import (
	"crypto/rand"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"strings"
	"time"
)

const cleanupEnv = "GEMINI_TAB2API_UPDATE_CLEANUP"

func (p *Plan) unpack(archive string) error {
	src, err := os.Open(archive)
	if err != nil {
		return err
	}
	defer src.Close()
	p.backup = filepath.Join(p.dir, rand.Text()+".old.exe")
	return copyProgram(p.staged, src)
}

func (p *Plan) replace() error {
	// A running Windows executable may be renamed but cannot be overwritten.
	if err := os.Rename(p.target, p.backup); err != nil {
		return err
	}
	if err := os.Rename(p.staged, p.target); err != nil {
		if restoreErr := os.Rename(p.backup, p.target); restoreErr != nil {
			p.dir = "" // Never let Discard remove the only copy of the original.
			return fmt.Errorf("安装失败（%v），请从 %s 手动恢复旧版本：%w", err, p.backup, restoreErr)
		}
		return err
	}
	return nil
}

func (p *Plan) rollback() error {
	if err := os.Rename(p.target, p.staged); err != nil {
		return err
	}
	if err := os.Rename(p.backup, p.target); err != nil {
		_ = os.Rename(p.staged, p.target)
		return err
	}
	return nil
}

func (p *Plan) prepareCleanup(cmd *exec.Cmd) {
	cmd.Env = append(os.Environ(), cleanupEnv+"="+filepath.Base(p.dir)+"/"+filepath.Base(p.backup))
}

// Cleanup runs in the restarted process. Only remove this launch's randomly
// named backup after the previous executable is no longer mapped.
func Cleanup() {
	value := os.Getenv(cleanupEnv)
	if value == "" {
		return
	}
	_ = os.Unsetenv(cleanupEnv)
	dir, name, ok := strings.Cut(value, "/")
	if !ok || !regexp.MustCompile(`^\.gt2a-update-[0-9]+/[A-Z2-7]{26}\.old\.exe$`).MatchString(value) {
		return
	}
	exe, err := os.Executable()
	if err != nil {
		return
	}
	path := filepath.Join(filepath.Dir(exe), dir, name)
	folder, err := os.Lstat(filepath.Dir(path))
	if err != nil || !folder.IsDir() || folder.Mode()&os.ModeSymlink != 0 {
		return
	}
	old, err := os.Lstat(path)
	if err != nil || !old.Mode().IsRegular() || !validProgram(path) {
		return
	}
	go func() {
		for range 60 {
			if !unchanged(path, old) {
				return
			}
			if os.Remove(path) == nil {
				_ = os.Remove(filepath.Dir(path))
				return
			}
			time.Sleep(250 * time.Millisecond)
		}
	}()
}
