//go:build linux

package platform

import (
	"errors"
	"os/exec"
	"strings"
)

func CopyToClipboard(text string) error {
	for _, args := range [][]string{
		{"wl-copy"},
		{"xclip", "-selection", "clipboard"},
		{"xsel", "--clipboard", "--input"},
	} {
		cmd := exec.Command(args[0], args[1:]...)
		cmd.Stdin = strings.NewReader(text)
		if err := cmd.Run(); err == nil {
			return nil
		}
	}
	return errors.New("clipboard unavailable: no working wl-copy, xclip or xsel")
}
