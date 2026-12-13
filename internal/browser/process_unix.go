//go:build !windows

package browser

import (
	"errors"
	"os/exec"
	"syscall"
)

func (b *ManagedBrowser) start(args []string) error {
	cmd := exec.Command(b.Path, args...)
	cmd.SysProcAttr = &syscall.SysProcAttr{Setpgid: true}
	if err := cmd.Start(); err != nil {
		return err
	}
	pid := cmd.Process.Pid
	b.PID = pid
	b.kill = func() error {
		select {
		case <-b.done:
			return nil
		default:
		}
		err := syscall.Kill(-pid, syscall.SIGKILL)
		if errors.Is(err, syscall.ESRCH) {
			return nil
		}
		return err
	}
	go func() {
		cmd.Wait()
		close(b.done)
	}()
	return nil
}

func (b *ManagedBrowser) requestClose() {
	// Signal Chromium first so it can flush its profile and stop its children.
	_ = syscall.Kill(b.PID, syscall.SIGTERM)
}
