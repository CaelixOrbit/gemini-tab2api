//go:build windows

package updater

import (
	"errors"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
)

func ApplySelfReplace(newBinaryPath string, beforeRelaunch CleanupFunc, relaunchArgs []string) error {
	exePath, err := os.Executable()
	if err != nil {
		return err
	}
	oldPath := exePath + ".old"
	if err := os.Rename(exePath, oldPath); err != nil {
		return fmt.Errorf("back up executable: %w", err)
	}
	rollback := func(err error) error {
		if restoreErr := os.Rename(oldPath, exePath); restoreErr != nil {
			return errors.Join(err, fmt.Errorf("restore executable: %w", restoreErr))
		}
		return err
	}
	if err := os.Rename(newBinaryPath, exePath); err != nil {
		if err := copyBinary(newBinaryPath, exePath); err != nil {
			return rollback(fmt.Errorf("install replacement: %w", err))
		}
	}
	if beforeRelaunch != nil {
		if err := beforeRelaunch(); err != nil {
			return rollback(fmt.Errorf("prepare relaunch: %w", err))
		}
	}
	cmd := exec.Command(exePath, relaunchArgs...)
	if err := cmd.Start(); err != nil {
		return rollback(fmt.Errorf("relaunch: %w", err))
	}
	cmd.Process.Release()
	return nil
}

func copyBinary(src, dst string) error {
	in, err := os.Open(src)
	if err != nil {
		return err
	}
	defer in.Close()
	out, err := os.CreateTemp(filepath.Dir(dst), ".update-*")
	if err != nil {
		return err
	}
	defer os.Remove(out.Name())
	_, copyErr := io.Copy(out, in)
	if err := errors.Join(copyErr, out.Close()); err != nil {
		return err
	}
	return os.Rename(out.Name(), dst)
}
