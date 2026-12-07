package updater

import (
	"errors"
	"os"
	"strconv"
	"strings"
)

var Version = "dev"

type CleanupFunc func() error

func CurrentVersion() string {
	return Version
}

func IsNewerVersion(latest, current string) bool {
	l, lpre, ok := parseVersion(latest)
	if !ok {
		return false
	}
	if strings.TrimPrefix(current, "v") == "dev" {
		return true
	}
	c, cpre, ok := parseVersion(current)
	if !ok {
		return false
	}
	for i := range l {
		if l[i] != c[i] {
			return l[i] > c[i]
		}
	}
	if lpre == "" || cpre == "" {
		return lpre == "" && cpre != ""
	}
	left, right := strings.Split(lpre, "."), strings.Split(cpre, ".")
	for i := range min(len(left), len(right)) {
		a, b := left[i], right[i]
		if a == b {
			continue
		}
		an, aerr := strconv.ParseUint(a, 10, 64)
		bn, berr := strconv.ParseUint(b, 10, 64)
		switch {
		case aerr == nil && berr == nil:
			return an > bn
		case aerr == nil:
			return false
		case berr == nil:
			return true
		default:
			return a > b
		}
	}
	return len(left) > len(right)
}

func parseVersion(version string) (numbers [3]uint64, pre string, ok bool) {
	core, _, _ := strings.Cut(strings.TrimPrefix(version, "v"), "+")
	core, pre, _ = strings.Cut(core, "-")
	parts := strings.Split(core, ".")
	if len(parts) != len(numbers) {
		return numbers, "", false
	}
	for i, part := range parts {
		n, err := strconv.ParseUint(part, 10, 64)
		if err != nil {
			return numbers, "", false
		}
		numbers[i] = n
	}
	return numbers, pre, true
}

func CleanupOldBinary(exePath string) error {
	err := os.Remove(exePath + ".old")
	if errors.Is(err, os.ErrNotExist) {
		return nil
	}
	return err
}
