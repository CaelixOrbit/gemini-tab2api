//go:build !windows

package platform

import (
	"context"
	"errors"
	"os/exec"
	"syscall"
)

func findBrowser(kind BrowserKind) string {
	names := []string{"google-chrome", "google-chrome-stable", "chrome"}
	if kind == BrowserEdge {
		names = []string{"microsoft-edge", "microsoft-edge-stable", "msedge"}
	}
	for _, name := range names {
		if path, err := exec.LookPath(name); err == nil {
			return path
		}
	}
	return ""
}

func (b *ManagedBrowser) start(_ context.Context, args []string, extensionDir, _, startURL string) error {
	cmd := exec.Command(b.Path, append(args, "--load-extension="+extensionDir, startURL)...)
	cmd.SysProcAttr = &syscall.SysProcAttr{Setpgid: true}
	if err := cmd.Start(); err != nil {
		return err
	}
	pid := cmd.Process.Pid
	b.PID = pid
	b.stop = func() error {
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
