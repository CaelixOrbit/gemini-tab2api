//go:build windows

package platform

import (
	"bytes"
	"os/exec"
	"unicode/utf16"
)

func CopyToClipboard(text string) error {
	clipboard := make([]byte, 0, 2*len(text))
	for _, unit := range utf16.Encode([]rune(text)) {
		clipboard = append(clipboard, byte(unit), byte(unit>>8))
	}
	cmd := exec.Command("clip.exe")
	cmd.Stdin = bytes.NewReader(clipboard)
	return cmd.Run()
}
