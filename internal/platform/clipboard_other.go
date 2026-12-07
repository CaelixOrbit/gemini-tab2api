//go:build !windows && !darwin && !linux

package platform

import "errors"

func CopyToClipboard(text string) error {
	return errors.New("clipboard is not supported on this platform")
}
