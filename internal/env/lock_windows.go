//go:build windows

package env

import (
	"errors"
	"fmt"

	"golang.org/x/sys/windows"
)

type Lock struct {
	handle windows.Handle
}

func AcquireLock(e Env) (*Lock, error) {
	handle, err := windows.CreateMutex(nil, false, windows.StringToUTF16Ptr(e.LockName))
	if errors.Is(err, windows.ERROR_ALREADY_EXISTS) {
		windows.CloseHandle(handle)
		return nil, fmt.Errorf("gemini-tab2api (%s) is already running", e.Mode)
	}
	if err != nil {
		return nil, err
	}
	return &Lock{handle: handle}, nil
}

func (l *Lock) Release() error {
	if l.handle == 0 {
		return nil
	}
	err := windows.CloseHandle(l.handle)
	l.handle = 0
	return err
}
