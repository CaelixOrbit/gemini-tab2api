//go:build !windows

package platform

import (
	"context"
	"errors"
	"os"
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

func stopRegistrationBrowser(_ context.Context, process *os.Process) error {
	return process.Signal(syscall.SIGTERM)
}

func (b *ManagedBrowser) start(args []string) error {
	cmd := exec.Command(b.Path, args...)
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
