//go:build !windows

package updater

import "errors"

func ApplySelfReplace(newBinaryPath string, beforeRelaunch CleanupFunc, relaunchArgs []string) error {
	return errors.New("in-place updates are only supported on Windows")
}
